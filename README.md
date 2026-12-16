# offstage

A separate desktop for coding agents on Hyprland. The stable Linux release
supports x86-64 Arch, Omarchy, openSUSE Tumbleweed, Ubuntu 26.04 LTS,
Debian 13, and [Fedora 45](#install). Windows remains in beta.

Launch native apps on a virtual screen, drive the bundled Bare browser, and
save repeatable tests. Open a mirror to watch. You can take control in the
mirror and return the same screen to the agent.

Offstage directs routine app input to the agent screen. Apps run with your
user permissions. Use it with agents and apps you trust. See
[Security](SECURITY.md) for the isolation and diagnostic boundaries.

offstage was called hyprcage before 0.10. To move an existing install, remove
the old plugin (`/plugin uninstall hyprcage@hyprcage-mrwick1`), install the new
one (see below), and run `install.sh` once. The installer removes the old
binary, its agent registrations and its notification unit. On its first run,
offstage moves the old config, state and browser profiles to the new name.

When an agent needs a graphical application for itself, to test a UI, take
screenshots or drive an app, it should not do it on your desktop. offstage
gives it a screen of its own: a [cage](https://github.com/cage-kiosk/cage)
compositor with its own output and its own seat, in memory. Hyprland never
learns that screen exists, so your monitors, workspaces, focus and cursor
are never touched, and the desktop scripts that watch for a monitor being
plugged in never fire. You watch the agent work through a mirror window on
a spare workspace, or not at all. It works on any Hyprland desktop, Omarchy
included, with Claude Code, Codex, Cursor, Gemini CLI, Windsurf, OpenCode or
any other MCP client.

## Browser

Bare is the bundled browser. Installation requires both `bare-mcp` and
`bare-drive`, verified against the Bare version in the Offstage release manifest.
A missing or invalid download fails installation. Chrome is not required.

The offstage MCP server exposes Bare's native tools as `browser_*`:
`browser_open`, `browser_snapshot`, `browser_act`, `browser_find`,
`browser_run_steps`, `browser_run_suite`, and the other Bare tools.
Use a unique `session` and close it with `browser_close` when done.
Headless browsing needs no screen or desktop connection.

On Linux, create an offstage screen and pass `screen` to every browser call to
show the session there. offstage routes its Wayland connection into that screen.
The mirror and screen recording work with this visible browser. Use one browser
session per screen and `crop: "none"` for recording. Destroying the screen closes
its browser process. Bare runs headlessly on Windows.

Bare uses its own engine. Chrome DevTools, Lighthouse, CDP emulation, performance
traces and heap snapshots are not part of this browser interface. Use Bare's
console, network and diagnosis tools. Browser compatibility must be checked with
the target app.

`offstage browser` now serves Bare MCP on stdin/stdout. Its former screen/URL
arguments and Chrome profile option are removed. The `OFFSTAGE_NO_BARE` and
Windows `-NoBare` options are rejected. offstage is the only agent route to
Bare. Remove a standalone `bare` MCP registration: it gives the agent a second
set of browser tools, and Bare no longer accepts `--workspace`.

## Install

Closed-beta testers on Linux: read [docs/beta-linux.md](docs/beta-linux.md).

**Claude Code**

```
/plugin marketplace add mrwick1/offstage
/plugin install offstage@offstage-mrwick1
```

The plugin fetches its binary on first start. If cage is missing, the agent
asks for it through a password dialog the first time it needs a screen.

**Terminal**

```
curl -fsSL https://raw.githubusercontent.com/mrwick1/offstage/main/install.sh | bash
```

Installs cage, the latest release, and registers offstage with every agent
found on the machine. Options come after `bash -s --`:

```
curl -fsSL https://raw.githubusercontent.com/mrwick1/offstage/main/install.sh | bash -s -- --agents codex,cursor
```

| Option | Effect |
|---|---|
| `--agents claude,codex,gemini,cursor,windsurf,opencode` | register only these agents (default: every agent found) |
| `--agents none` | register no agent |
| `--channel stable` or `--channel beta` | select a release channel; a managed install keeps its channel by default |
| `--rollback` | switch to the previous verified Linux release and hold updates |
| `--uninstall` | remove the installed binaries and agent registrations; keep saved state and settings |
| `--uninstall --purge` | also delete Offstage configuration, state, and data |
| `OFFSTAGE_VERSION=v0.1.0` | install that release instead of the latest |
| `OFFSTAGE_FROM_SOURCE=1` | build with Go instead of downloading |

To pin the script itself to a version as well, fetch it from the tag:

```
curl -fsSL https://raw.githubusercontent.com/mrwick1/offstage/v0.1.0/install.sh | OFFSTAGE_VERSION=v0.1.0 bash
```

**Ubuntu and Debian (x86-64)**

The installer uses a verified Cage build for each distribution.
For desktop features, start Offstage from a Hyprland session. On Ubuntu 26.04
LTS, install Hyprland from the Ubuntu archive. On Debian 13, enable
[trixie-backports](https://backports.debian.org/Instructions/) and install
the tested compositor and libraries:

```sh
sudo apt update
sudo apt install hyprland/trixie-backports libxkbcommon0/trixie-backports \
  libwayland-server0/trixie-backports libwayland-client0/trixie-backports
```

Use a kernel with graphics driver support. In the Debian cloud VM, the
regular `linux-image-amd64` kernel supplied the VirtIO GPU driver after a
reboot. Headless browser workflows do not need a Hyprland session.

Install the latest stable release:

```sh
curl -fsSL https://raw.githubusercontent.com/mrwick1/offstage/v0.11.4/install.sh | bash
offstage doctor
```

**Fedora 45 (x86-64)**

Use the terminal installer. It installs Offstage's dependencies through
DNF. Install Hyprland separately and start a Hyprland session for desktop
features. The Fedora 45 VM used the Fedora Cage package and
[Hyprland 0.57.2 from COPR](https://github.com/AshBuk/Hyprland-Fedora)
with SELinux enforcing.

**From source** (Go ≥ 1.27)

```
git clone https://github.com/mrwick1/offstage && cd offstage
make build && install -Dm755 offstage ~/.local/bin/offstage
offstage setup && offstage config && offstage doctor
```

## Windows preview

Windows runs the bundled Bare browser headlessly by default. You can opt in to
headed Chrome on a private Windows desktop if Chrome is installed. Desktop
tools and recording are unavailable on Windows.

Install the Windows beta from PowerShell. It needs no admin rights.

```
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/mrwick1/offstage/main/install.ps1)))
```

The script verifies the four Windows executables against `release.tsv` before
it installs them in `%LOCALAPPDATA%\offstage\bin`. It writes the configuration
to `%APPDATA%\offstage` and registers the MCP server with Claude Code and Codex.
Use `-Channel stable` to select the latest stable tag or set
`$env:OFFSTAGE_VERSION` to pin a specific tag. Older prereleases without a
manifest require a pin. The Claude Code plugin launcher uses the same script.

- **Tools**: the `browser_*` tools and `report_issue`, plus the native app
  tools below.
- **Needs**: the bundled `bare-mcp.exe` and `bare-drive.exe`, and
  `offstage-apps.exe` for native apps.
- Bare sessions end when the MCP server stops. Close each session with
  `browser_close` before handing back.

For headed Chrome, start Offstage from a signed-in Windows desktop session.
Call `screen_create` with `{"kind":"windows-chrome"}`. Pass the returned screen
name to `chrome_navigate` and the page tools (`snapshot`, `act`, and
`screenshot`). To watch, run `offstage mirror <screen>`. The window shows a
read-only view of the page. Close it any time. Call `screen_destroy` to close
Chrome and remove its temporary profile.

For native apps, call `screen_create` with `{"kind":"windows-apps"}`, then
`app_launch`. The apps run on the human's desktop. Tell the human before each
launch: the new window can show and take the focus for a moment. offstage then
puts it behind the human's windows and removes it from Alt-Tab. `snapshot`,
`find` and `act` work through UI Automation and do not take the focus.
`screenshot` captures one window. Pointer tools, `key` and `hover` are refused.
`screen_destroy` closes only the apps that offstage started.

## Agents

| Agent | Tools | Skill | Screens of a finished session |
|---|---|---|---|
| Claude Code | plugin | plugin | closed at once |
| Codex | `codex mcp add` | `~/.codex/skills` | closed by the safety timer |
| Cursor | `~/.cursor/mcp.json` | `~/.cursor/skills` | closed by the safety timer |
| Gemini CLI | `gemini mcp add` | | closed by the safety timer |
| Windsurf | `~/.codeium/windsurf/mcp_config.json` | `~/.codeium/windsurf/skills` | closed by the safety timer |
| OpenCode | `~/.config/opencode/opencode.json` | `~/.config/opencode/skills` | closed by the safety timer |
| Any MCP client | `offstage mcp` on stdio | `skills/offstage/SKILL.md` | closed by the safety timer |

The installer registers offstage with every agent it finds. To choose,
`install.sh --agents codex,cursor` limits it to those, and `--agents none`
skips the step. Only the Claude Code plugin carries session hooks, which
close an agent's screens the moment its session ends. Elsewhere, the safety
timer closes them within 15 minutes.

On Linux, the installer uses the Offstage plugin when Claude Code exposes its
MCP server in the current project. Otherwise, it can add a user-scoped
`offstage` entry. The installer keeps existing entries. If both entries
appear in `claude mcp list`, inspect the direct entry with
`claude mcp get offstage`. If it is an old user registration you want to
retire, run `claude mcp remove --scope user offstage`.

## Usage

The agent gets `screen_create`, `app_launch`, `screenshot`, `click`, `type`,
`key`, `scroll`, `drag`, `wait`, `windows`, `screen_destroy` and a few more.
Its skill tells it to use a screen for anything it launches for itself, one
application per screen, and to close it when done.

`screenshot` returns the image inline. With `path`, it writes the image to that
file and returns the path as text, so the image stays out of the agent's
context. `path: "auto"` writes `<cache dir>/offstage/shots/<screen>-<time>.png`.

The agent reads a screen as text before it looks at an image. `snapshot`
lists the elements of the screen, one per line, with a ref, a role, a name
and screen coordinates. `act` clicks, types, presses keys, hovers or scrolls
on a ref and returns what changed. `find` waits for an element by name or
value. The text comes from the first source that answers: the DevTools
protocol (CDP), then AT-SPI, then OCR with tesseract. The first line of a
snapshot names the source. For CDP-backed native app snapshots, launch an Electron app with
`app_launch` and `debug: true`: offstage opens a DevTools port on 127.0.0.1
for it. GTK and Qt apps need the AT-SPI bus, and OCR needs `offstage setup`.
`offstage doctor` checks both.

`steps` runs a script of native-app steps in one call, by locator instead of
ref: `click role=button name="Save"`, `type role=textbox name="Name" "text"`,
`key ctrl+s`, `scroll LOC down`, `expect LOC visible`. One step per line. It
stops at the first failure and replies `ok (N steps, X ms)` or `FAILED line
N: ...`. A locator that matches no element or more than one fails. An `expect`
line retries for `timeout_ms` (default 2000). It works on Linux (AT-SPI) and
on Windows `windows-apps` screens (UI Automation), where `key` and `hover` are
refused as for `act`.

A screen normally opens a mirror window on one of your spare workspaces, 6
to 9 by default. Switch to it with your usual workspace binding to watch the
agent live. The mirror starts in **View only**. On Linux, focus the mirror
and press **F8** to take control of its cage. Wait for **Control on**. Move,
click, scroll and type in the focused mirror. Clipboard contents stay on
their own side.

Press **F8** again to return the same screen and apps to the agent. Leaving
the mirror releases held keys and buttons and pauses local input. The agent
stays paused until handback. Screenshots and snapshots still work. If the
mirror exits during takeover, run `offstage mirror -recover <screen>` to
return the screen after the controller exits. You can also destroy it.

`offstage mirror <screen>` opens the window. Use `-close` when it is in
view-only mode. Every tool has a command-line twin: `offstage create`, `launch`, `shot`, `click`,
`type`, `destroy`, `mirror`, `list`, `config`, `doctor`, `snapshot`, `act`,
`find`.

### Task lifecycle (Linux)

Use `task_create` to group a server process and screens. Launch the server with `task_launch`, and pass `task_id` to `screen_create`. Inspect state and logs with `task_inspect`. Call `task_close` to stop owned resources. See [task lifecycle](docs/task-lifecycle.md).

### Saved browser state

Use `browser_save_state` to save cookies, localStorage and sessionStorage under
a name. Pass `file` to persist state between server runs. Use
`browser_ensure_session` to restore it and check that the login still works.
State files contain live credentials. Never commit or share their contents.
Legacy Chrome profiles are not imported into Bare. Existing profile files stay
on disk and can still be managed with `offstage profile`.

### Browser tests

`offstage test DIR [--workers N] [--filter TEXT] [--junit FILE] [--var NAME=VALUE]... [--secrets FILE]` runs a Bare
suite folder: `setup.steps` (the login) and one `NAME.steps` for each test. It
prints the Bare summary. The exit code is 0 when all tests pass, 1 when a test
fails and 2 when the run could not start (bad arguments, missing folder, no
Bare). `--junit FILE` writes a JUnit XML file with one testcase for each
`NAME.steps`. `--var NAME=VALUE` (repeatable) sets `${NAME}` in the steps.
`--secrets FILE` reads `NAME=value` lines whose values stay out of the output.
The command works on Linux and Windows.

An agent saves a manual check as a test with `browser_save_test` (`path` of a
`.steps` file, optional `from` and `overwrite`). It writes the successful Bare
calls of the session and the `expect` lines the agent passed. Typed text stays
out of the file: `fill` lines use `${TEXT_N}`, so pass those as `vars` (or
`--var TEXT_1=...` to `offstage test`).

### Offline review

Pass `--html FILE` to `offstage test` to write a private HTML review with a
status for each test and the line and reason category of known failures.

```sh
offstage test tests/ --html review.html \
  --before-checkpoint baseline/home --after-checkpoint candidate/home
```

For native app steps, pass `report_path` to the `steps` MCP tool. Its review
includes the status of each step, including steps skipped after a failure.
Use `before_checkpoint` and `after_checkpoint` to select images in that tool.

The run keeps its test failure status when export fails. The report requires
a new `.html` file in an existing directory. It opens offline and keeps test
and step names, status, and failure categories. Raw
commands and traces stay in their original outputs. Each optional `RUN/NAME`
must identify an existing checkpoint owned by the calling session. A missing,
foreign, or oversized checkpoint appears as unavailable. Selected images
are embedded in the file. Review their contents before sharing the file.

## Configuration

A screen is a virtual monitor of `width` × `height` pixels. Screenshots have
exactly that size and clicks use those coordinates. 1280x800 is what vision
models read without downscaling. Above 2000 px a side, screenshots are scaled
and clicks lose precision, hence the ceiling. Each screen is a compositor of
its own, with an output only it can see, so Hyprland never learns of it and
your monitors, workspaces, focus and cursor are never touched. You watch a
screen through the mirror, an ordinary window on one of your workspaces.

The installer writes `~/.config/offstage/config.toml` with every key at its
default, so changing a setting is editing a line. `offstage config` writes
it again if it is missing and never touches one that exists. The file is
read by every command, so a change applies to the next screen or mirror
without restarting anything. A key offstage does not know, or a value out of
range, makes it refuse the whole file rather than run on the defaults in
silence.

The tool profile is one top-level key. Write it before the first `[table]`.
The default, `tools = "core"`, hides the low-level tools (`double_click`,
`move`, `type`, `key`, `scroll`, `drag`, `batch` and the Bare `browser_route`,
`browser_emulate`, `browser_storage`, `browser_downloads`,
`browser_notifications`, `browser_links`) to save tokens. `act`, `steps` and
`browser_act` cover their use. `tools = "all"` registers every tool.
`OFFSTAGE_TOOLS=all` wins over the file.

```toml
[screen]
width = 1280          # a new screen is this wide, and so is every screenshot of it
height = 800          # and this tall, 1280x800 being what vision models read best
max_width = 3840      # refuse a wider screen, whichever agent asks for it
max_height = 2160     # refuse a taller one
max_per_session = 4   # screens one agent session may hold at once, 0 lifts the limit
mirror = true         # open the window you watch a screen through, unless the agent says otherwise
notify = true         # tell you, through your desktop notifications, when a screen opens or closes

[workspaces]
mirror = [6, 9]       # the mirror windows land here, never on a workspace holding something else

[mirror]
group = "session"     # session: one workspace per agent session, its mirrors tiled side by side
                      # pack: mirrors of every session share a workspace until it is full
                      # screen: one workspace per mirror, each fullscreen
per_workspace = 4     # mirrors a workspace holds before the next one is used (session and pack)
fps = 30              # most frames per second the mirror asks for, and it asks none when idle or hidden

[lifecycle]
safety_timer = "15m"  # close a screen this long after the session that opened it died

[cage]
renderer = "auto"     # auto tries the GPU first and falls back, gles or pixman forces one
render_device = ""    # DRM node cage renders on, empty to follow your compositor's GPU
```

**Several screens at once.** Each screen is its own compositor, with its own
output, seat, applications and mirror window. An agent can hold several
(four per session by default, `max_per_session`), and closing one leaves the
others untouched. Where the mirror windows go is `mirror.group`. With
`"session"` every mirror of one agent session lands on the same workspace
and Hyprland tiles them, four screens in one glance, and your usual
fullscreen key enlarges the one you want to read. Another session takes the
next workspace. With `"pack"` the mirrors gather whatever their session,
and a workspace fills up before the next one is used: two agents with two
screens each share one. `per_workspace` says when a workspace is full, four
by default, and a seat freed by a closed screen is taken again first. With
`"screen"` each mirror takes a workspace of its own, fullscreen. In every
case a workspace freed by a closed screen goes back into the pool.

**The mirror window.** `mirror` is a default, not a rule. With `mirror = true`
every screen opens its window unless the agent has a reason not to, for
instance a long batch you never asked to watch. With `mirror = false` no
screen opens one unless the agent judges that this one is worth showing you.
Agents are told to leave the choice to you unless you said something about
watching. When a screen has no mirror, `offstage list` gives the reason in
`mirror_note`, and `offstage mirror <screen>` opens one at any time (with
`-close` to take it away). A mirror opened later gets a workspace from the
same pool, and when the pool is empty the request is refused rather than
the window opened on the workspace you are looking at. The window keeps the
screen's proportions whatever its own shape, with dark bars around the image
rather than a stretched or cropped one. The mirror only asks for a frame
when its window is visible and the screen has changed, so a hidden or idle
mirror costs nothing.

## Compatibility

Arch Linux and derivatives, Hyprland ≥ 0.50 in either configuration mode
(`hyprland.conf` or `hyprland.lua`), any launcher, any desktop shell.
Verified on Hyprland 0.56 with vanilla Arch and with Omarchy, on a real GPU
and under software rendering. The aarch64 build is tested under emulation
only.

A screen creates no Hyprland output and emits no monitor event, so nothing
on your desktop reacts to it. Hyprland is only asked to place the mirror
window, and only when there is one. Everything else, including a screen
created while no compositor is running at all, needs nothing from it.

Browsers and Electron apps are single-instance: launch them in a cage with
their own profile, or with yours closed.

## Security

offstage isolates the agent from your graphical session, not from your
system: applications in a cage run as you. See [SECURITY.md](SECURITY.md).

## Development

`make build`, `make test`. Architecture and the VM test suite:
[docs/development.md](docs/development.md).

## License

MIT

## Fork additions (mrwick1/offstage)

This fork adds recording (`record`), the bundled Bare browser (`browser_*`), the clipboard of a screen (`clip`), control of the human's own desktop (`screen: "desktop"` on the perception and pointer tools, `desktop_*`, and the `notify_*` tools with the `offstage-notifyd` user unit), `show`, a waybar module, and openSUSE support in the installer. See `contrib/README.md` `docs/superpowers/specs/2026-09-29-hyprcage-fork-design.md` and `docs/superpowers/specs/2026-09-30-hyprcage-desktop-design.md`.

The fork is also verified on openSUSE Tumbleweed with Hyprland 0.56.2 (Lua configuration, one monitor at scale 1, `input:follow_mouse = 2`). On openSUSE, the fork's installer also installs `at-spi2-core`, because GTK does not pull it in there. The `tesseract-ocr` package 5.5.3-2.1 crashes when it exits. offstage keeps the output that tesseract writes before the crash. The verification record is at the end of `docs/superpowers/specs/2026-09-30-hyprcage-desktop-rulings.md`.

### Built-in agent

`offstage agent -screen NAME "task"` gives a task to a Claude model. The model works on one screen through the `snapshot`, `steps`, `click` and `screenshot` tools. It reads the screen as text (the `mixed` source) and takes a screenshot only when the text is not enough. Set `ANTHROPIC_API_KEY`, and `ANTHROPIC_BASE_URL` for a proxy. The flags are `-model` (`opus` by default, `sonnet`, `haiku` or a model id), `-max-turns` (20) and `-timeout` (3m). When the guard blocks an action, the agent asks at the terminal. With no terminal, it denies the action.

On the human's desktop, pass `-screen desktop -window CLASS` (an app class or a window address) and add `-overlay` to show the work on screen. `offstage-overlay` draws the agent's cursor, its clicks, its words and an approval card for guard blocks, plus a Stop button. Every other pixel passes clicks through to the windows below. Build it with `cargo install --path contrib/overlay` (GTK 4 and gtk4-layer-shell). The agent starts it from `PATH` when it does not run. The overlay exits after 120 s with no message.

`-context FILE` keeps earlier tasks in a file, so that a later task can follow up on them ("reply to him too"). The model prunes the file itself with a `forget` tool, and leaves a note in place of what it drops. You can edit or delete the file between tasks.

`offstage agent -serve` stays running and takes tasks from the overlay. After each task, the agent adds the tokens to `$XDG_STATE_HOME/offstage/agent-usage.json` (one total per day, last 31 days) and logs the day's total. A `point` tool lets the model circle or arrow a spot on the overlay when you ask where something is. After a click or a steps call, the agent watches the accessibility tree for up to 3 s and tells the model what appeared, what went away and when the screen settled. The guard also asks before a target named Send, Submit, Post or Pay. Each task works on the window that had focus, and the memory file defaults to `~/.local/state/offstage/agent-context.json`. The agent refuses tasks while a screen locker runs. Do not run it as a systemd unit named `offstage-*`: offstage stops such units when no screen owns them.

On the desktop, the agent gets the open windows with each task. Write your shortcuts and habits in `~/.config/offstage/desktop.md`; the agent reads the file at each task. Its `hotkey` tool presses keys on a uinput keyboard named `offstage-hotkey`, so Hyprland runs your own shortcuts. The keyboard gets an empty `kb_options`, so `alt` means Alt even when your layout swaps keys. An entry `type TEXT` types into whatever has the keyboard, such as rofi. It needs write access to `/dev/uinput`, for example with the udev rule `KERNEL=="uinput", SUBSYSTEM=="misc", TAG+="uaccess", OPTIONS+="static_node=uinput"` and `modprobe uinput`.

The agent has more desktop tools. `window` launches an app by command or desktop-entry name, and focuses, moves or closes a window through Hyprland, without the launcher. `clipboard` reads and writes the clipboard with `wl-paste` and `wl-copy`. `wait_loaded` waits until the window's tree stops changing. When a step fails because the page changed under it, the agent waits, finds the element again by role and name, and tries once more. In a browser window with a full accessibility tree, the agent reads the tree without OCR: a read takes about 0.1 s instead of 2.4 s. `agent -serve` turns on the session accessibility switch (`org.a11y.Status.IsEnabled`). Firefox and Chrome read it when they start, so restart them once after the first start of the agent.
