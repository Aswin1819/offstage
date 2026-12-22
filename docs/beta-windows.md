# offstage beta guide: Windows

This guide is for the public Windows beta.

On Windows, the bundled Bare browser runs headlessly. It opens no desktop window. Native apps run on a `windows-apps` screen (see Known limits).
Headed Chrome is available as an opt-in mode. It runs on a private Windows
desktop and has a read-only mirror.

All results so far come from a Windows 11 VM. Nobody has verified this build on
real Windows hardware. Anything about GPU or hardware behavior is not verified.

## Requirements

- Windows 11, x64.
- An agent that speaks MCP. Claude Code is the main target.
- A beta key is optional. It lets you send diagnostic reports to the beta relay.

You need no admin rights. The installer changes no system setting. It installs
Bare and its driver. Chrome is not required. Recording is unavailable.

The Claude Code plugin hooks run through Git Bash. Without Git Bash, Claude
Code runs them in PowerShell, where they fail. The session goes on, but screens
then close only when the MCP server stops. Install Git for Windows to avoid
this.

Claude Code gives the session-end hook about 1.5 seconds. A slow Git Bash
start can pass that limit, for example on the first run after boot. Claude Code
then prints `SessionEnd hook [...offstage-hook session-end] failed: Hook
cancelled`. This message is harmless. No data is lost. Open screens close when
the MCP server stops. To give the hook more time, set
`CLAUDE_CODE_SESSIONEND_HOOKS_TIMEOUT_MS`, for example to `5000`.

## Install (beta build)

The Windows installer starts new installs on the beta channel. Use
`-Channel stable` to select the latest stable release tag. Windows is still
in beta on both channels. Once a release is installed, the installer keeps
its channel unless you specify a different channel or pin a release.

Set `OFFSTAGE_VERSION` to install an exact release. Older prereleases such
as `v0.11.0-beta.22` require a pin because they predate `release.tsv`.

```
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/mrwick1/offstage/main/install.ps1))) -Channel beta -Agents none
```

The installer puts the four executables in `%LOCALAPPDATA%\offstage\bin`.
The manifest supplies the Bare version and the checksum of each executable.
The installer checks every file before replacing the installed files. For an
older pinned prerelease with no manifest, it uses the published SHA256SUMS.
It keeps existing configuration and browser profiles.

`-Agents none` leaves registration to the Claude Code plugin. To register
Offstage with Codex as well, use `-Agents codex`.

The installer does not put `offstage.exe` on your PATH. The commands in this
guide need it there. Run this once in PowerShell, then open a new terminal:

```
[Environment]::SetEnvironmentVariable('Path', [Environment]::GetEnvironmentVariable('Path', 'User') + ";$env:LOCALAPPDATA\offstage\bin", 'User')
```

Check the install:

```
offstage doctor
```

The Bare check must show `ok`. A missing browser binary fails the check.

For Claude Code, install the plugin from the `beta` branch as well. Run this
in a terminal:

```
claude plugin marketplace add mrwick1/offstage#beta
```

Then, in Claude Code:

```
/plugin install offstage@offstage-mrwick1
```

The plugin pins the beta build. Its launcher (`bin\offstage-mcp.cmd`) runs
`install.ps1 -BinaryOnly` to verify or repair the pinned payload. When the
payload is already installed, the launcher starts the server at once and runs
this check in a hidden background process. The new build then loads in the
next session. A first install still finishes before the server starts. Managed
releases update through the installer as a unit. If you selected a stable
release, the launcher verifies or repairs that exact release.

Turn on auto-update once, so that new betas arrive by themselves. In Claude
Code, run `/plugin`, open the **Marketplaces** tab, select `offstage-mrwick1`
and select **Enable auto-update**. Claude Code then checks the marketplace
in each session, a few minutes after your first message. When it finds a new
beta, it shows `Plugin updated: offstage`. The next start of Claude Code loads
the new plugin, and the plugin installs the matching Offstage binary for
beta-channel installs.

To update at once instead, run `claude plugin update offstage@offstage-mrwick1`
in a terminal, then restart Claude Code.

offstage also checks the `beta` branch when a session starts, at most once
an hour. When a newer beta exists, it starts the update and shows a message.
The new version loads after `/reload-plugins` or a restart of Claude Code.
Once a day, when a beta key is stored, offstage also tells the relay that you
use offstage. It sends the plugin version and the platform, nothing else. To
turn the checks off, set `OFFSTAGE_NO_UPDATE_CHECK=1`.

What changed in each beta, and what to retest:
[docs/beta-changes.md](beta-changes.md).

## Beta key

Arjun sends your key privately. It starts with `osk_`. Never post it anywhere.

Store it once:

```
offstage report login
```

Paste the key and press Enter. offstage saves it in
`%APPDATA%\offstage\beta-key`. The file sits in your user profile.

You can use the `OFFSTAGE_BETA_KEY` environment variable instead. It takes
priority over the file.

Without a key, reports wait on your machine. They are not lost.

## What works on Windows

Use the bundled Bare browser through `browser_*`. Use `report_issue` to
report Offstage problems.

For headed Chrome, install Google Chrome and start the MCP client from an
interactive Windows login.

1. Call `screen_create` with `{"kind":"windows-chrome"}`.
2. Call `chrome_navigate` with the returned screen name and a URL.
3. Use `snapshot`, `act`, `find`, `read_page`, `screenshot` or the coordinate
   input tools. Coordinates are page pixels.
4. To watch, run `offstage mirror <screen>` or use the `mirror` tool.
   Closing the mirror lets the agent continue. The mirror shows page content.
5. Call `screen_destroy` to close Chrome, its mirror, and its temporary profile.

## What the agent reports and when

The agent calls `report_issue` when offstage itself fails:

- A tool returns an error that the arguments did not cause.
- A tool returns success, but the action did not happen.
- A tool touched your desktop, cursor or focus.
- offstage crashed or did not start.

The agent does not report bugs in the app under test, wrong arguments, or an
action that the guard blocked on purpose. It files one report per problem.

A manual `report_issue` call saves a local preview. The agent shows you the
preview and file list. After you agree, the agent queues that saved bundle
with `preview_id` and `confirmed: true` in the same MCP session. After a
restart, use the CLI to review and send a saved preview.

With `report.diagnostics = true` and `report.agent_rule = true`, offstage
can add a reporting rule to `~/.claude/CLAUDE.md` and `~/.codex/AGENTS.md`.
offstage keeps the rule between `<!-- offstage:beta-reporting` markers and
skips symlinked files. Use `offstage agent-rule print` to see the rule or
`offstage agent-rule remove` to remove it.

After a crash, the next tool result tells the agent that crash files wait.
A crash preview includes the files when `report.logs = true`.

You can also file a report yourself:

```
offstage report --title "Screenshot is black" --expected "the page shows" --actual "black image" --screen <screen> --area install
```

`--area` is one of `crash`, `isolation-leak`, `install`, `desktop` or `bare` (a problem with the bare browser server,
`bare-mcp`). Only `--title` is required. The command saves a preview.
Use `offstage report list` to find its ID, `offstage report inspect ID` to
review it, and `offstage report send ID --yes` to send that copy.

Reports go to a relay at `https://beta.mrwick.dev`. The relay files them in a
private tracker. You get no tracker account. Each report gets an ID such as
`OFS-12`.

## What a report holds and what is removed

A report is a zip bundle. It can hold:

- `trace.jsonl`: the tool calls on the screen, in order. The calls carry
  arguments, results and error codes.
- `env.txt`: the offstage version, OS, agent client name, Bare browser binary
  and your `config.toml`.
- `session-trace.jsonl`: the tool calls of the whole agent session, up to 500.
- `blocks.jsonl`: up to 200 failed tool calls from the session and their
  error text.
- `bare/journal.jsonl`: the Bare browser calls of the session. It keeps the
  operation, the locator, the origin and path of a URL, and the result. It
  keeps the length of typed text and of eval code, never the text or the code.
- With `report.logs = true`, `logs/` and `log.txt` contain native logs
  and app output. Bare diagnostics, network and console logs also require
  this setting.
- With `report.images = true`, MCP reports can include an element tree and
  a screenshot of the agent screen.
- With `report.logs = true`, a crash report can include `crashes/`.

Before the bundle leaves your machine, offstage removes:

- Your home directory. It becomes `~`.
- Your user name and host name. They become `<user>` and `<host>`.
- Tokens, keys, passwords and cookies.
- URL query strings and fragments.
- Email addresses.
- Typed text. The trace keeps its length only.

The relay removes the same data again.

The screenshot and the element tree show the page that the agent opened. Check
a report with a dry run if that worries you.

The bundle stays under 4 MB. If it is larger, offstage drops the screenshot,
then the logs, then the session trace, then the block log.

## Settings

The `[report]` table is in `%APPDATA%\offstage\config.toml`. To write the file
with the defaults, run `offstage config`.

```
[report]
url = "https://beta.mrwick.dev"
diagnostics = false
confirm = false
images = false
logs = false
agent_rule = true
```

| Key | Default | Effect |
|---|---|---|
| `url` | `https://beta.mrwick.dev` | The relay. Do not change it. |
| `diagnostics` | `false` | Enables automatic reports and the agent rule. |
| `ping` | `true` | Sends the version and the platform to the relay once a day. `false` turns it off. |
| `confirm` | `false` | Turn on to disable automatic reports while diagnostics are enabled. Manual reports always require approval. |
| `images` | `false` | Includes screenshots and snapshots in MCP reports. |
| `logs` | `false` | Includes native logs, app output, Bare diagnostics, and crash files. |
| `agent_rule` | `true` | Keeps the reporting rule when diagnostics are enabled. |

Build a report and see it without sending it:

```
offstage report --title "test" --dry-run
```

The command prints the report text and the file list. It also prints the folder
of the bundle. Only an explicit send can send a CLI preview.

Retry previously approved reports. Legacy reports stay on disk until you
explicitly send or discard them:

```
offstage report flush
```

Show the state of a report you filed:

```
offstage report status OFS-12
```

## Turning reports off

Set `diagnostics = false` and restart the MCP server to stop new automatic
reports. Previously approved reports can still retry. Use `images = false`
and `logs = false` to limit what new bundles include.

Without a beta key, approved reports wait in the local queue.

To stop sending reports completely, delete the key:

```
Remove-Item $env:APPDATA\offstage\beta-key
```

Reports then stay in the queue on your machine. To send again, run
`offstage report login`.

## Bare: the bundled browser

Bare is required. The installer verifies and installs `bare-mcp.exe` and
`bare-drive.exe` in `%LOCALAPPDATA%\offstage\bin`. A missing download or invalid
checksum fails installation. `-NoBare` and `OFFSTAGE_NO_BARE=1` are rejected.

Use offstage's `browser_open`, `browser_snapshot`, `browser_act` and other
`browser_*` tools. No `screen_create` is needed. Close each session with
`browser_close`. The server closes its browser process when it stops.
Existing standalone Bare registrations stay unchanged.
`offstage doctor` fails when either browser binary is missing.
Report a Bare problem with `report_issue`, area `bare`.

## Update or roll back

Run the PowerShell installer again to update the installed channel. Restart
your MCP client so it uses the new executables.

To return to a previous release, pin its tag in a new PowerShell window.
This example reinstalls v0.11.3 and keeps your settings and browser profiles.

```powershell
$env:OFFSTAGE_VERSION = 'v0.11.3'
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/mrwick1/offstage/main/install.ps1)))
Remove-Item Env:OFFSTAGE_VERSION
```

If you use the beta plugin, it may resume updates on the next agent start.
Run the installer with `-BareOnly` to repair the managed payload for the
installed tag.

## Uninstall

Run the installer again with `-Uninstall`. This removes the managed payload and MCP registrations. Saved settings and browser profiles stay.

```
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/mrwick1/offstage/main/install.ps1))) -Uninstall
```

The managed payload includes the bundled Bare executables. If you installed
the Claude Code plugin, also run
`/plugin uninstall offstage@offstage-mrwick1` in Claude Code.

## Known limits

- Desktop input and recording are unavailable on Windows.
- Native apps (`windows-apps` screens) run on the human's desktop, behind the human's windows. A launch can show the window and take the focus for a moment. Only UI Automation actions work: no pointer, `key` or `hover`.
- Bare uses its own engine. Check compatibility with the target app.
- For Bare diagnostics, use browser console, network and diagnosis tools.
- Bare passed the Windows 11 VM browser test. Physical Windows verification is pending.
