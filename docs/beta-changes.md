# offstage beta changes

This file lists what changed in each beta build, newest first. Testers and
their agents read it after an update. "Retest" names what to try again.

Each build is a GitHub pre-release with the same name. The plugin from the
`beta` branch pins the newest build.

## v0.11.5-beta.13 (2026-12-24)

- Bare v0.1.50 rolls out with this build (Linux and Windows). It brings
  these Bare changes since v0.1.49:
  - OFS-139: inline SVG shapes with `fill-rule="evenodd"` now show their
    holes. Retest: a path with an inner subpath shows a hole in the
    screenshot.
  - OFS-141: the CSS `translate` property reads `calc()` lengths in its
    two-value form, so Tailwind v4 `translate-x-*` classes move elements.
  - OFS-142: an inline SVG with a `viewBox` and a CSS height takes its
    width from the aspect ratio. Flex siblings no longer collapse to 0px.
  - OFS-143: `overflow: hidden` on a box with `border-radius` clips its
    children to the round corners in screenshots.
  - Also: WebRTC call work behind the opt-in `BARE_WEBRTC=1` switch. It is
    off by default.

## v0.11.5-beta.12 (2026-12-24)

- Linux: `destroy` now ends VS Code and other Chromium-based apps that
  moved out of the screen's process group (OFS-132). Before, VS Code kept
  running after its screen closed. Retest: launch `code` in a screen,
  destroy the screen, and check that no `code` process is left.
- Linux: `steps` `type "text"` without a locator, and `act` `type` or `key`
  without a ref, now send the input to the focused element. This helps in
  terminals and editors that show no text field in the snapshot. The
  `desktop` screen and Windows app screens still need an element.
  Retest: type into a focused terminal without a locator.
- Bare v0.1.49 rolls out with this build (Linux and Windows). It brings
  these Bare changes since v0.1.48:
  - OFS-130: `import()` started by `browser_eval` now resolves, also for
    CDN ES modules. Retest: eval an `await import(...)` of a CDN module.
  - OFS-131: a full localStorage now drops the oldest origin instead of
    failing every new site. Notion pages no longer show an error page.
  - OFS-133: pages can subclass IntersectionObserver, MutationObserver and
    ResizeObserver. The HubSpot signup page no longer throws.
  - OFS-134: selectors with an unclosed `[` or `(` work as in Chrome, and
    `form.<name>` gives the named control. The Zoho CRM signup form submits.
  - OFS-135: `StorageEvent` exists. The ElevenLabs sign-in page loads.
  - OFS-136: Bare offers zstd like Chrome. amazon.in search no longer
    answers 503.
  - OFS-137: a form whose target names an iframe loads its reply in that
    iframe, not in the whole tab.
  - OFS-138: `setTimeout` and `setInterval` accept a string handler.
    ASP.NET dropdowns post back again.
  - Also: video frames paint, CSS `:has()`, Web Audio and WebAssembly
    streaming subsets, AnimationEvent and TransitionEvent, a caret in email
    and number fields, and centred absolute boxes.

## v0.11.5-beta.11 (2026-12-23)

- Windows: the beta guide now explains the message `SessionEnd hook
  [...offstage-hook session-end] failed: Hook cancelled` after a short
  `claude -p` run (OFS-128). Claude Code stops a session-end hook after
  about 1.5 seconds, and a cold Git Bash start can pass that limit. The
  message is harmless. Set `CLAUDE_CODE_SESSIONEND_HOOKS_TIMEOUT_MS` to a
  higher value to remove it. Retest: run a short `claude -p` and, if the
  message shows, set the override and run it again.
- Bare v0.1.48 rolls out with this build (Linux and Windows). It brings
  these Bare changes since v0.1.47:
  - OFS-120: a page with no doctype (quirks mode) no longer centers table
    cell text inside `<center>`. Hacker News titles are left-aligned again.
    Retest: open news.ycombinator.com and check the story titles.
  - OFS-123: a file input now draws its "Choose File" button and the chosen
    file name, or "No file chosen". Retest: take a screenshot of a page with
    `<input type=file>`.
  - OFS-127: screenshots now apply SVG `opacity`, `fill-opacity` and
    `stroke-opacity`. Two-tone icons keep their light tone. Retest: take a
    screenshot of an inline SVG icon that uses opacity.
  - OFS-125 (Linux, `bare --window`): Ctrl+L then Ctrl+V now replaces the
    URL in the address bar instead of appending to it. Ctrl+A selects it.
  - The `bare --window` browser also gets an error page for a failed load,
    history, bookmarks, session restore and a file dialog for file inputs
    (Linux). The page engine adds `CDATASection`, `ProcessingInstruction`
    and a first `MediaSource`.

## v0.11.5-beta.10 (2026-12-22)

- Bare v0.1.47 rolls out with this build (Linux and Windows). It brings
  this Bare change since v0.1.46:
  - OFS-119: a tab that a page opens with `window.open` now shares live
    `localStorage`, cookies, IndexedDB and caches with its opener
    (`sessionStorage` stays per tab). A write in one tab fires a `storage`
    event in the other tabs. Retest: open a second tab from a page, write or
    clear `localStorage` in one tab, and check that the other tab sees it.

## v0.11.5-beta.9 (2026-12-22)

- Bare v0.1.46 rolls out with this build (Linux and Windows). It brings
  these Bare changes since v0.1.44:
  - OFS-118: CSS `box-shadow` now parses and paints, inset and outer.
    `CSS.supports` and `getComputedStyle` report it. Retest: take a
    screenshot of inputs or cards styled with box-shadow borders and check
    that the borders show.
  - OFS-117: WebCrypto now imports RSA-OAEP public keys from JWK, encrypts
    with RSA-OAEP and supports `wrapKey`. Sign-in pages that encrypt the
    password in the page, such as AWS IAM Identity Center, now work.
    Retest: sign in to such a page in Bare.
  - Heavy apps use less memory: scope data is packed, equal strings are
    shared, and the Linux builds use jemalloc. Retest: leave a heavy app
    open for a few minutes and report memory growth.

## v0.11.5-beta.8 (2026-12-21)

- Bare v0.1.44 rolls out with this build (Linux and Windows). It brings
  these Bare changes since v0.1.43:
  - OFS-115: CSS rules nested in a style rule now apply. Tailwind v4
    responsive variants such as `lg:hidden` now hide the element at desktop
    widths. Nested `&:hover` rules are still not applied. Retest: open a
    Tailwind v4 page at 1440 px and check that mobile-only overlays are
    hidden.
  - OFS-116: when a tool call panics, the error now names the file and
    line of the panic. Retest: if a call fails with "the call panicked",
    report it again with the new error text.
  - Long-idle pages give back more memory: idle heaps are compacted more
    often. Retest: leave a heavy app open in Bare for a few minutes and
    report memory growth.

## v0.11.5-beta.7 (2026-12-19)

- Bare v0.1.43 rolls out with this build (Linux and Windows). It brings
  these Bare fixes since v0.1.42:
  - OFS-112: the first `browser_act` with no earlier snapshot now returns
    the short page card, not the full outline. Retest: open a large page
    and click a button with no `browser_snapshot` first.
  - OFS-113: the text typed in a page field no longer paints on top of a
    fixed modal. Retest: type in a field, open a modal over it, take a
    screenshot.
  - OFS-114: a padded `text-overflow: ellipsis` label that fits is no
    longer cut with "…" in a screenshot. Retest: screenshot a page with
    truncated badges or labels.
  - OFS-96: `browser_open` takes `vitals: true`. The page then gets
    `layout-shift` and `largest-contentful-paint` entries, so CLS and LCP
    can be measured. Retest: measure CLS on a page that moves content.
  - OFS-82: while a deferred or module script downloads, timers, promise
    jobs and fetch replies keep running. An `await` in `browser_eval` no
    longer stays pending. Retest: open the Vite React app from the report.
  - OFS-67: Cloudflare Turnstile now returns a token with the test site
    key. A real site key is not tested. Retest: complete a Turnstile form.
  - OFS-18: a navigation ends shortly after the load event. Requests the
    page starts after load no longer hold it. Navigation is faster, most
    of all on Windows. Retest: time a tour of heavy pages.
  - Also: `toFixed` rounds a tie up as in Chrome, a new tab shows its
    address in `browser_sessions` at once, and a not-ready note names a
    document that has not arrived yet.

## v0.11.5-beta.6 (2026-12-18)

- Bare v0.1.42 rolls out with this build (Linux and Windows). It brings
  four Bare fixes since v0.1.41:
  - OFS-101: `browser_act` takes `force: true` for click, dblclick and
    press on an `aria-disabled` element. A natively disabled control is
    still refused. Retest: click an `aria-disabled` button with
    `force: true`.
  - OFS-11: a click on a target in the window but under a sticky bar
    scrolls the target clear first. Retest: click a switch under a sticky
    footer.
  - OFS-67: an iframe inside a shadow root now loads. Cloudflare Turnstile
    now creates its challenge frame, but it still returns no token, so a
    captcha form still cannot be completed.
  - OFS-80 (Windows): a second `browser_open` on a profile that another
    session of the same process holds now says so, as on Linux.
  - Bare also uses less memory in a long idle session.
- Fix (OFS-103, Linux): the plugin launcher serves the installed build at
  once and updates in the background. A slow download no longer makes the
  MCP server miss the 30 s connect timeout. Retest: start a new agent
  session right after a plugin update.
- Fix (OFS-111, Windows): `offstage create` now says that it works only on
  Linux and names the `screen_create` kinds for Windows, instead of
  `cage_missing`. Retest: run `offstage create` on Windows.
- The daily beta ping is on again by default (`report.ping`). It sends
  only the version and the platform. Set `report.ping = false` to turn it
  off. Reports and the agent rule stay opt-in.

## v0.11.5-beta.5 (2026-12-17)

- Bare v0.1.41 rolls out with this build (Linux and Windows). Fix
  (OFS-109): Bare now draws Malayalam text with a built-in Noto Sans
  Malayalam face and shapes its clusters. Malayalam labels and buttons no
  longer render as blank space in screenshots. Bare still does not load web
  fonts, so `document.fonts` stays empty. Retest: take a screenshot of a
  page with Malayalam text.
- New: `snapshot` and `steps` take `source: mixed`. It reads the
  accessibility tree and adds OCR text that the tree does not name, such as
  file names in a file manager icon view. OCR text gets `o<n>` refs that
  `act` can click. Tested on Linux. Retest: snapshot a file manager icon
  view with `source: mixed`.
- New: op `open` for `act` and `steps` clicks, then presses Return. A
  `steps` locator such as `name="beta"` now also finds OCR text with the
  mixed source, and waits up to `timeout_ms` for it to appear. Tested on
  Linux. Retest: open a folder by name in one `steps` call.
- New (Linux, experimental): `offstage agent -screen NAME "task"` gives a
  task to a Claude model that works on one screen. It needs
  `ANTHROPIC_API_KEY`. You can skip this one.

## v0.11.5-beta.4 (2026-12-16)

- Bare v0.1.40 rolls out with this build (Linux and Windows). Fix (OFS-107):
  a textarea whose value is set by script now counts that value in its
  scrollHeight. Auto-sizing multiline fields, such as the Material UI
  multiline TextField, no longer get zero height and fail as hidden. Fix
  (OFS-108): a box moved with `transform: translate(...)` paints and
  hit-tests above its in-flow siblings. A field moved by a translate no
  longer fails as covered by the element below it. Retest: fill a multiline
  Material UI field, and a sign-in form that slides the password field in.
- Changed (Linux and Windows): `offstage report` run by hand attaches the
  newest agent session. The report then carries the Bare journal, the block
  log and the session trace of that session. Check the file list in the
  preview before you send. Retest: file a report with `offstage report`
  after a Bare session.

## v0.11.5-beta.3 (2026-12-15)

- Bare v0.1.39 rolls out with this build (Linux and Windows). Fix (OFS-105):
  `browser_act` with `op=press` counts a focus move as an effect. Tab on a
  button that moves the focus to the next field no longer reports "no
  effect". A "covered" failure now ends with the layout of both elements.
  Retest: keyboard navigation with Tab through a form.
- Fix (OFS-103, Windows): the MCP server starts at once when a payload is
  installed. A plugin update to a new build downloads in the background and
  loads in the next session, so a slow link no longer makes the server miss
  the 30 s connect timeout. A first install still installs before the server
  starts. Linux is not changed. Retest: the first session after a plugin
  update on Windows.
- Changed (Linux and Windows): every report carries the Bare journal and the
  block log, without the logs setting. The journal keeps the length of typed
  text and eval code, never the text or code. The logs setting still controls
  native logs, app output, Bare diagnostics and crash files.

## v0.11.5-beta.2 (2026-12-12)

- Bare v0.1.38 rolls out with this build (Linux and Windows). Fix (OFS-102):
  `Intl` has date and number data for 31 more locales, such as `id-ID`,
  `de-DE`, `fr-FR`, `ja` and `zh`. `toLocaleDateString`, `toLocaleString`,
  `DateTimeFormat`, `NumberFormat`, `PluralRules` and `Segmenter` now format
  in these locales instead of en-US. `RelativeTimeFormat`, `ListFormat`,
  `DisplayNames` and `Collator` stay English. Retest: pages that format dates
  or numbers in a non-English locale.

## v0.11.5-beta.1 (2026-12-11)

- Bare v0.1.37 rolls out with this build (Linux and Windows). Installs now
  get the newest Bare of each release; the previous builds pinned v0.1.34.
  Fix (OFS-89): `ByteLengthQueuingStrategy` and `CountQueuingStrategy` exist,
  and a `ReadableStream` accepts a strategy `size`. Fix (OFS-90, OFS-92):
  module scripts up to 128 MiB load, and a module that fails names itself.
  Fix (OFS-91): canvas 2D `stroke()` and path `fill()` paint pixels. Fix
  (OFS-95): scripts can set `startTime` and `currentTime` of an Animation, so
  hover animations and their timers keep working. Fix (OFS-98):
  `TextDecoder` accepts `latin1` and other windows-1252 labels. Retest: large
  Vite dev apps, canvas charts, animated hover menus, and pages that decode
  latin1 text.
- Changed (Linux and Windows): the server instructions are shorter. The
  rules stay the same.

## v0.11.3-beta.1

- The Windows installer verifies the Offstage and Bare payloads from the
  release manifest. It registers Codex on a clean profile and keeps the
  selected release channel.
- Windows waits for a packaged app to attach its content before it claims
  the window. Retest Calculator and Notepad on a `windows-apps` screen.
- Ubuntu 26.04 LTS and Debian 13 now use the verified Cage payload for
  their distribution. Retest a visible browser window with Hyprland.

## v0.11.0-beta.22 (2026-12-04)

- Fix (Linux, OFS-81): `steps` no longer fails with "no element matches"
  after a snapshot fell back to OCR before the app was ready. Retest:
  `snapshot` on an empty screen, `app_launch`, then `steps` with a
  `role=tab` click.
- Fix (Linux and Windows): a resumed agent session keeps its screens. Before,
  `offstage gc` could destroy them 2 minutes after the resume.
- Faster (Linux): native snapshots of GTK 4 apps read the AT-SPI cache in
  one call.
- Changed (Linux and Windows): offstage starts Bare with every tool, so the
  `browser_*` tool list stays the same with the new Bare.
- Bare v0.1.33 rolls out with this build. `browser_find` ranks candidates
  with a learned ranker by default. Fix (OFS-80): an open on a profile that
  another session of the same agent holds says so and names the next step.
  Fix (OFS-83): `truncate` text that fits its box no longer paints an
  ellipsis. Fix (OFS-84): invisible reCAPTCHA Enterprise gives a token, so
  forms that use it submit. Retest: a form with invisible reCAPTCHA, and
  `find` on your usual pages.

## v0.11.0-beta.21 (2026-12-03)

- New (Windows): a `windows-apps` screen drives native Windows apps through
  UI Automation. Call `screen_create` with `{"kind":"windows-apps"}`, then
  `app_launch`, `snapshot`, `find` and `act`. The app window can show and
  take the focus for a moment at launch. Pointer and key tools are refused
  on this screen.
- Changed (Linux and Windows): the default tool list is now `core`. It hides
  13 low-level tools, such as `type`, `key`, `scroll`, `drag` and
  `browser_route`. Set `OFFSTAGE_TOOLS=all` to get every tool.
- New (Linux and Windows): `offstage test` runs a saved step file, with
  `--var` and `--secrets`. `browser_save_test` saves a Bare journey as a step
  file. Native snapshots accept `expect` lines and a diff since a rev.
- Fix (Linux, OFS-72): `screen_create` waits longer for a slow cage and
  fails at once when cage exits. offstage also finds the runtime directory
  when `XDG_RUNTIME_DIR` is unset.
- Fix (Linux and Windows, OFS-75): an HTTP error page (404, 403, 410) no
  longer counts toward an automatic report.
- Fix (Linux, OFS-78): `find` keeps waiting until its timeout when a page is
  slow to answer, instead of failing with `cdp_unreachable`.
- Faster (Linux): native clicks use the AT-SPI action, the tree is read in
  parallel and `act` settles sooner. Snapshots show values, descriptions,
  labels and nesting. Bare calls of different sessions run at the same time.
- Bare v0.1.32 rolls out with this build (Linux and Windows). `act` can find
  its target from a query and fill a whole form in one call. A repeat
  snapshot of an unchanged page replies "no change". `run_suite` runs a
  failed test once more and marks a pass as flaky. Tool replies are shorter.
- Retest: on Windows, a `windows-apps` screen with Notepad; on Linux,
  `screen_create` on a loaded machine and `find` across a slow navigation;
  in Bare, three `browser_open` calls on a 404 page, then check that no
  `[auto]` report is filed.

## v0.11.0-beta.20 (2026-12-02)

- New (Windows): an opt-in headed Chrome screen on a private desktop. Call
  `screen_create` with `{"kind":"windows-chrome"}`, then `chrome_navigate`.
  Run `offstage mirror <screen>` to watch the page. Your own desktop, focus
  and cursor stay untouched.
- Docs (Linux and Windows, OFS-71): the offstage skill now says that Bare
  does not load web fonts. Bare draws all text with three built-in faces. A
  font check that shows only the generic family is expected, not a bug.
- Bare v0.1.24 rolls out with this build (Linux and Windows). A custom
  checkbox now matches by its wrapping label (OFS-70). A page scrolls to the
  URL fragment after a load and after a fragment navigation (OFS-69). A
  reused DOM node no longer keeps the class list of the old node (OFS-68).
  Same-origin popup callbacks now reach the opener, element matches are
  ranked better, and an idle page uses less CPU and memory.
- Retest: on Windows, a `windows-chrome` screen with a mirror; in Bare, a
  checkbox inside a label, a link to `#section` on a long page, and a page
  that rebuilds a list in place.

## v0.11.0-beta.19 (2026-11-28)

- Fix (Linux and Windows, OFS-65): a Bare call refused for wrong arguments
  (`invalid_arguments`) no longer counts toward an automatic report. Before,
  three such refusals in a row on one tool filed an `[auto]` report. Other
  Bare failures still count.
- Bare v0.1.22 rolls out with this build (Linux and Windows). A `blob:`
  iframe now loads its document, and `window.open` with an empty URL opens
  no tab (OFS-64).
- Retest: three `browser_act` calls with a wrong argument in a row, then
  check that no `[auto]` report is filed; a page with a `blob:` iframe.

## v0.11.0-beta.18 (2026-11-26)

- Fix (Linux and Windows, OFS-57): a Bare screenshot that is withheld
  because a secret shows on the page no longer counts toward an automatic
  report. Before, three such refusals in a row filed an `[auto]` report.
- Bare v0.1.21 rolls out with this build (Linux and Windows). A step with a
  syntax error, such as a `fill` text without quotes or an `expect` without a
  state, now fails as a bad argument and says what is missing (OFS-58).
  Grafana 13 pages now load (OFS-59). It also adds IndexedDB that persists in
  a saved profile, sends ArrayBuffer request bodies as bytes, and fixes
  several layout and DOM errors.
- Retest: three `browser_screenshot` calls on a page that shows a secret;
  `browser_ensure_session` with a wrong step; a Grafana login page.

## v0.11.0-beta.17 (2026-11-24)

- Bare v0.1.19 rolls out with this build (Linux and Windows). Pages with
  WebSocket connections now support compressed messages
  (permessage-deflate). An idle open WebSocket no longer uses CPU in the
  browser. A page event with several listeners no longer crashes Bare when
  memory is reclaimed between two listeners.
- Retest: a page that uses a WebSocket (chat or live updates), and a page
  that sends messages between frames or workers.

## v0.11.0-beta.16 (2026-11-22)

- Fix (Linux and Windows, OFS-21): `act` now lists at most 50 added and 50
  removed lines in its diff and ends with a count of the rest. A new
  `max_changes` input changes the limit; a negative value lists everything.
  Before, a click on a long dropdown could return tens of thousands of
  characters.
- Fix (relay, OFS-48): a report that matches a Closed item now files a new
  item. Before, it went to the closed item and nobody saw it.
- Bare stays at v0.1.16 with this build. The Bare fixes for OFS-19, OFS-21,
  OFS-26, OFS-31, OFS-46 and OFS-47 come in a later build.
- Retest: an `act` click that opens a long dropdown.

## v0.11.0-beta.15 (2026-11-18)

- Change: the offstage instructions now teach the Bare loop: verify on the
  page, not on the click receipt; refs end at navigation; read the page
  before you retry a side effect. Report a Bare problem with `report_issue`,
  area `bare`. Before, this text came from Bare and did not reach the agent.
- Change: offstage no longer sets `BARE_MCP_REPORT`. The next Bare release
  drops it and the `--workspace` option.
- Remove a standalone `bare` MCP registration. Use only `browser_*`.
- Internal: the unused `bin/offstage-bare-mcp` launcher is removed.
- Retest: nothing by hand; the build arrives within an hour.

## v0.11.0-beta.14 (2026-11-17)

- Fix (Linux, OFS-22): `type` on a headless screen now presses Return for
  each `\n` and Tab for each `\t`. Before, they went in as characters, so
  form submit and key handlers did not run. Cage screens and Bare do not
  change. Windows builds do not expose `act`, so Windows does not change.
- Internal: PR checks and a relay hook for automatic fixes.
- Retest: nothing by hand; the build arrives within an hour.

## v0.11.0-beta.13 (2026-11-17)

- New: the offstage MCP server updates itself while it runs. About once an
  hour it checks the `beta` branch, downloads a newer build, checks it
  against `SHA256SUMS`, and replaces the binary and Bare. Then it restarts
  when it is idle: no tool call running, and no screen, recording, task or
  browser session open. Claude Code starts the new build on the next tool
  call. With Codex, the agent is told once to restart the MCP server.
  `[update] auto = false` or `OFFSTAGE_NO_AUTO_UPDATE=1` turns it off.
- Fix (Linux, shipped in beta.11, not listed there): a beta binary
  updates to the final release. The launcher compared versions with `sort -V`, which ranks `v0.11.0` below
  `v0.11.0-beta.8`.
- Bare v0.1.3 (out since beta.11) arrives with the daily Bare update: serif font families draw
  with Noto Serif; SVG text has `dominant-baseline`,
  `getComputedTextLength`, `getSubStringLength` and rotated or skewed text;
  an `<svg>` with a border or padding draws in its content box.
- Retest: nothing by hand. Leave a session open; later builds now arrive
  in it within about an hour.

## v0.11.0-beta.12 (2026-11-17)

- Change: offstage checks the `beta` branch for a new build at most once an
  hour, when a session starts. It was once a day. The usage ping and the
  Bare update stay daily. A session that stays open does not check again.
- Retest: nothing by hand. This build arrives with your next daily check;
  later builds arrive within an hour of a session start.

## v0.11.0-beta.11 (2026-11-17)

- Change: `report_issue` returns at once. The report is queued and sent in
  the background, with retries after 30 s, 2 min and 10 min. A report that
  an ended session left in the queue goes with the next session.
- New: offstage files some reports by itself, with the title prefix
  `[auto] `: an internal error, a capture or transport failure, the same
  tool failing 3 times in a row on one screen, or a desktop call after a
  failure on the agent's screen. At most 20 for each session. Nothing is
  filed with `[report] confirm = true`.
- New: each failed tool call, `browser_*` included, adds one redacted line
  to `blocks.jsonl` in the state directory. The log stays on the machine.
  Reports carry the lines of the session.
- New: reports carry the tool calls of the whole session in
  `session-trace.jsonl`, the agent client, and on Linux the cage renderer.
- New: the installers and the session start add a short reporting rule to
  `~/.claude/CLAUDE.md` and `~/.codex/AGENTS.md`, between offstage markers.
  Text outside the markers never changes. A symlinked file is skipped.
  `offstage agent-rule remove` removes it; `[report] agent_rule = false`
  keeps it out.
- Retest: nothing by hand. Use offstage as usual; the reports arrive by
  themselves. Check that your instruction file has the offstage block, or
  run `offstage doctor`.

## v0.11.0-beta.10 (2026-11-17)

- Change: offstage no longer pins a Bare release. The installers take the
  newest release of `mrwick1/bare`, and the daily update check brings Bare
  up to date in the background. `OFFSTAGE_BARE_VERSION=vX.Y.Z` still pins
  one.
- Fix (Bare v0.1.2, OFS-7): a d3 tree no longer draws stacked in the
  top-left corner. Bare now paints the SVG `transform` attribute and SVG
  `<text>`, has `transform.baseVal` (d3 transitions of `transform` run), and
  canvas `measureText` uses the size of `ctx.font`.
- Limits: SVG text is never turned or skewed. Glyphs are Noto Sans for every
  font family. `dominant-baseline` and `getComputedTextLength` are not built.
- New (Linux): desktop input is refused with `system_prompt` while a system
  prompt (polkit, pinentry, gcr-prompter, KDE wallet, ssh-askpass) has the
  focus, is the target or lies under the click. `[guard] prompt_classes`
  adds app ids.
- New (Linux): GTK and Qt file dialogs of an app in a screen stay in that
  screen. Electron dialogs still use the portal. `[screen] dialogs = "host"`
  turns it off.
- New (Linux): each screen gets its own audio output (a null sink, through
  `pactl`), so apps in a screen no longer play on the human's speakers.
  `condition_wait` takes an `audio` predicate (`playing: true` or `false`).
  `[audio] enabled = false` turns it off.
- Retest: pages with SVG charts or trees in `browser_screenshot`. On Linux,
  apps that play sound or open a file dialog.

## v0.11.0-beta.9 (2026-11-17)

- Fix (Windows, OFS-6): the plugin's launcher now updates a beta binary.
  Before, `install.ps1 -BinaryOnly` took every `-beta.N` version for a build
  from source and kept the first binary installed. The fix arrives with the
  plugin update, so no manual step is needed.
- Fix (Windows, OFS-6): an update no longer fails with "Cannot create a file
  when that file already exists" while other sessions run offstage. Each old
  binary gets a unique `.old-<ticks>` name. The next update removes the old
  copies that no session runs.
- Fix: `screen_create` adds the `hc-` prefix, and later calls with the name
  as given now find the screen.
- Fix: `app_launch` with `debug=true` gives a Chromium browser its own
  profile. Before, the page could open in the human's browser.
- Fix: a cage that fails to start is reported as `cage_failed`.
- Fix: a click on a node's own label no longer counts as covered.
- Fix: the audit keeps the error code of a failed Bare call.
- Fix: recording uses far less memory (about 54 MB at 1280x800) and
  `record_stop` no longer times out after a slow ffmpeg. Files are up to 2.5
  times larger.
- Retest: on Windows, check that `offstage version` prints v0.11.0-beta.9
  after the plugin updates. Long recordings.

## v0.11.0-beta.8 (2026-11-17)

- New: when a beta key is stored, the daily update check also pings the
  relay with the plugin version and the platform. Arjun then sees who uses
  offstage. `OFFSTAGE_NO_UPDATE_CHECK=1` turns the ping off too.

## v0.11.0-beta.7 (2026-11-16)

- New: Linux task tools group owned server processes, screens, and local
  artifacts. Use `task_create`, `task_launch`, `task_inspect`, and `task_close`.
  Server launch requires a working systemd user manager. Close tasks explicitly.
- New: `task_wait` waits for process exits. `condition_wait` observes native-app element
  presence or absence and DevTools requests. Failure conditions take precedence.
  An embedded action arms request observation before it sends input.
  `condition_cursor` supports a separate action followed by a wait.
- New: `task_timeline` retains bounded local evidence from actions, requests,
  console messages, owned process output, and failure page excerpts. It reports
  source gaps. Evidence remains readable after task closure.
- Limits: timeline collection occurs at tool boundaries and queries. It does
  not collect screenshots. Pattern redaction cannot remove every possible
  secret. Keep secrets out of test output. Bare reports are retained as partial text
  excerpts only after explicit console/network reads. Use Bare step assertions for browser postconditions; standalone
  request-start cursors are not available from Bare.
- Fix: failed Bare step assertions are tool errors. Timeline reads do not
  advance Bare console or network cursors.
- Retest: create a task, launch a local test server, and create its screen with
  the returned `task_id`. Trigger a controlled failed request. Read
  `browser_console` and `browser_network`, then `task_timeline`. Close the task, and confirm that only its resources stop.

- Bare is required. Missing or invalid browser downloads fail installation.
- The offstage MCP server exposes Bare through `browser_*` tools. New installs
  need no separate Bare MCP registration.
- Headless sessions need no screen. Visible Linux sessions run inside an owned
  offstage screen. Destroying that screen closes its browser process.
- Chrome browser tools and their DevTools tools are no longer exposed.
- Windows supports headless Bare sessions and reports. Recording is unavailable.
- `offstage browser` now serves Bare MCP on stdin/stdout. Its former URL,
  screen and profile arguments are removed. Existing Chrome profiles stay on disk.
- `OFFSTAGE_NO_BARE` and Windows `-NoBare` are rejected.

## v0.11.0-beta.6 (2026-11-16)

- New: the installers also install bare, a browser for scripted end-to-end
  journeys (`bare-mcp` and `bare-drive`, release v0.1.1 of `mrwick1/bare`).
  They check the files against the published SHA256SUMS, put them beside
  offstage, and register an MCP server named `bare` with each agent. A bare
  that is already registered stays as it is. The plugin starts bare through
  its own launcher. On Linux, the installer also installs `libxkbcommon`.
  Skip bare with `OFFSTAGE_NO_BARE=1` (Windows: `-NoBare`).
- New: `offstage doctor` warns when `bare-mcp` or `bare-drive` is missing.
- New: the agent reports a bare problem with `report_issue` and the area
  `bare`.
- Retest: run the installer again, then run `offstage doctor`. The line
  `bare` must say `ok`. Ask the agent to open a page with a bare tool.

## v0.11.0-beta.5 (2026-11-16)

- New: `report_issue` and `offstage report --type` take a type: `bug`
  (default), `doubt`, `suggestion` or `feedback`. The agent files a doubt
  when it is unsure how to use offstage, a suggestion when a tool or option
  would have helped, and feedback once at the end of a task that used
  offstage heavily. Only a bug needs `expected` and `actual`.
- New: each report holds more data for a repro: the Go and Chrome versions,
  the effective config, recent offstage logs (`log.txt`) and the duration of
  each tool call (`timeline.txt`). Private data is removed as before.
- New: when a session starts, offstage checks once a day for a newer beta.
  It starts the update and shows a message. Set `OFFSTAGE_NO_UPDATE_CHECK=1`
  to turn the check off.
- Retest: ask the agent to file a doubt, for example "file an offstage doubt
  about anything that was unclear". Check that the reply gives a report ID.

## v0.11.0-beta.4 (2026-11-16)

- Fix (Linux): the plugin launcher built offstage from source when Go was
  installed, and then never updated it. It now downloads the release that the
  plugin pins. It also replaces a binary that reports the version `source`.
- Docs: both guides explain how to turn on auto-update for the
  `offstage-mrwick1` marketplace.
- Retest (Linux): `offstage version` prints `v0.11.0-beta.4` after a restart
  of Claude Code.

## v0.11.0-beta.3 (2026-11-16)

- Fix (Windows): `install.ps1` no longer warns that ffmpeg is missing right
  after `winget install ffmpeg`. It reads the saved PATH first.
- Fix (Windows): `offstage doctor` no longer shows the Linux mirror settings.
- Retest (Windows): `offstage doctor` shows `chrome ok` and exits 0.

## v0.11.0-beta.2 (2026-11-16)

- Fix (Windows): the agent did not get the beta rule to file reports with
  `report_issue`. It now gets the same rule as on Linux.
- The offstage skill now also loads for a headless Chrome on Windows.

## v0.11.0-beta.1 (2026-11-16)

- New: Windows v1. A screen on Windows is one headless Chrome driven over
  DevTools. It has no window on the desktop. The browser tools, `snapshot`,
  `act`, `find`, `read_page`, `watch`, `devtools_*` and recording work.
  Native apps, `desktop_*`, `notify_*`, `clipboard_*` and `mirror` are not on
  Windows yet.
- New: `install.ps1` (user level, no admin), the plugin launcher
  `bin/offstage-mcp.cmd`, and `docs/beta-windows.md`.
- Fix: `offstage doctor` checks Chrome and ffmpeg on Windows.
- Fix: a dead headless screen no longer leaves its Chrome profile behind.
- Linux: no change in behaviour.

## v0.10.0-beta.2 (2026-11-16)

- Fix: the plugin named version 0.9.0, which has no release, so a new plugin
  install found no binary. The plugin now pins the beta build.
- New: `docs/beta-linux.md`, the Linux tester guide.

## v0.10.0-beta.1 (2026-11-16)

- First closed beta build. Linux only.
- hyprcage is now offstage. `install.sh` removes the old name and moves its
  settings, logs and browser profiles.
- Agents send beta reports with `report_issue`. Private data is removed first.
- `offstage report`: `login`, `flush`, `status` and `--dry-run`.
- `offstage replay` runs the trace of a report again on new screens.
- A panic in a tool returns the error code `internal` and saves a crash file
  for the next report.
