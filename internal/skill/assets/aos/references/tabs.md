# aos tab: browser and terminal tabs

Contents:

- Ids
- Who answers (macOS)
- Windows
- The page inside a browser tab: read, type, click, watch
- Accessibility close is best-effort
- Errors
- Windows Terminal tabs (Windows)

A browser or a terminal is just a window *kind*; `tab` reaches inside it.
macOS and Windows; Linux not yet (exit 2).

```bash
aos tab list                                   # every browser and terminal tab
aos tab list --kind=browser --json             # id, app, kind, window, index, title, url, cwd, active, source
aos tab list --app=Ghostty                     # one app (loose: chrome, ghostty, safari)
aos tab list --window=22626                    # one window (aos window id or the app's own)
aos tab focus --url=github.com/me/repo/pulls   # raise the window, select the tab
aos tab focus --title=Inbox --app=Chrome --exact
aos tab focus --cwd=aos --kind=terminal     # the terminal tab sitting in that folder
aos tab open https://example.com --app=Chrome  # prints the new tab's id; opens in the background
aos tab open https://example.com --app=Safari --new-window --focus   # --focus raises it and shows the tab
aos tab open --app=Ghostty --cwd=~/src/aos --command="task check"
aos tab send --id=ghostty:tab-group-1:tab-2 --text="ls -la"   # no focus needed
aos tab send --id=ghostty:tab-group-1:tab-2 --key=enter        # or ctrl+c
aos tab close --id=chrome:1658109204:1658109210                 # one tab, never the window
```

Text output marks the selected tab of each window with `*` and prints panes
(terminal splits) indented under their tab.

To run JavaScript in a page, or to be told about events in it, see
`references/browser-ext.md` (needs an extension the person loads once).

## Ids

`<app>:<app window id>:<tab id or index>[:<pane id>]`, as `tab list` prints
them. Pass them back verbatim.

- Chrome-family, Ghostty: the app's own tab id (survives other tabs closing).
- Safari, iTerm2, Terminal.app: the tab's 1-based index (changes when an
  earlier tab closes; list again).
- Accessibility fallback: `ax:<aos window id>:<n>` (macOS), `uia:<hwnd>:<n>`
  (Windows).

`window` in JSON is the aos window id (`window list`) when it could be matched
by app, bounds and title; `native_window` is the app's own. On macOS each
native tab is its own window, so a Ghostty or Terminal window's aos id changes
when you switch tabs; the native id does not.

## Who answers (macOS)

| app | via | list | focus | open | send | close |
|---|---|---|---|---|---|---|
| Chrome, Edge, Brave, Vivaldi, Chromium, Canary | JXA | title, url | yes | url, `--new-window`, `--focus` | no | yes |
| Safari | JXA | title, url | yes | url, `--new-window`, `--focus` | no | yes |
| Ghostty 1.3+ | JXA | title, cwd, panes | tab and pane | `--cwd`, `--command` | `--text`, `--key` | yes |
| iTerm2 | JXA | title, cwd, panes | tab and pane | `--cwd`, `--command` | `--text`, enter, ctrl+letter | yes |
| Terminal.app | JXA | title | yes | new window only | `--text` (runs it as a command) | only a window's single, idle tab |
| anything else | accessibility (AXTab) | title | yes (press/click) | no | no | cmd+w, best-effort (below) |

Apps that are not running are skipped, never launched. Each provider gets
1.5 s; one that times out is reported on stderr and the rest still print.

`--command` starts the tab with `$SHELL -lc '<cmd>; exec $SHELL -l'`, so the
command runs once and the tab stays open with a normal shell after it.

## Windows

Every app is read through UI Automation (TabItem): Edge, Chrome, Windows
Terminal, Notepad. Titles only, no URLs (Edge's "- Memory usage - NN MB" suffix
is stripped). Focus selects the tab. In Edge and Chrome, `open` and `close`
bring nothing to the front. `open` puts the tab in the topmost window of that
browser (or `--window=ID`) and leaves it selected there, so `tab read` works on
it at once. With `--new-window`, or when the browser is not running or has only
minimised windows, it opens a window below all others. While the browser itself
is in front, `open` is refused: wait, or pass `--focus`. `close` works then too
and leaves the shown tab as it is. Windows Terminal tabs need `--focus`
(`wt -w 0 new-tab -d DIR`). `send` is refused.
No URL or folder passes through `cmd.exe`: the browser exe is found in App
Paths and gets the URL as one argument after `--`; `wt.exe` gets argv with
`;` escaped. `--command` for Windows Terminal is a shell command by design
(`cmd /k <command>`). Close uses ctrl+w in Notepad (window in front),
ctrl+shift+w in Windows Terminal, and refuses apps it does not know.

## The page inside a browser tab: read, type, click, watch

```bash
aos tab read --id=ID                 # markdown; [e7] Message (textarea, empty)  [e8] Send (button)
aos tab read --id=ID --json          # + elements: ref, role, label, value
# Every page command takes --id, --url=<substring> or --title=<substring> (narrow with --app).
# Several matching tabs: exit 4 with the candidates — nothing is typed into a guessed tab.
aos tab type --id=ID --element=e7 --text="hi" --enter
aos tab type --id=ID --into=Message --text="hi"
aos tab click --id=ID --element=e8
aos tab click --id=ID --find=Send --role=button
aos watch tab --id=ID --match="Build finished" --timeout=5m   # exit 0 when it appears, 3 on timeout
aos watch tab --url=web.whatsapp.com --match="hi"              # name the tab by --url / --title (+ --app) instead of --id
aos watch tab --url=x --reload=30s --match="Book now" && aos tab click --url=x --find="Book now"
aos watch tab --url=x --reload=1m --gone="Out of stock" --timeout=2h   # exit 0 when the text is gone
aos watch tab --url=x --near="Price" --match="Sold out"                # only the 5 lines on each side of "Price"
```

- Read first, then act by ref. A ref is an identity (role + label + HTML id
  + the text before it + rounded bounds, remembered per tab and URL), not a
  position. When several elements still fit, it exits 4 with the candidates, so new chat
  messages above the box do not break it. Refs stay the same across reads (new
  elements get new numbers). Exit 3 when the element is gone or there was no
  read for this tab and URL. Read again.
- `--into` / `--find` match label, placeholder, title or description (exact
  first, then substring). Several matches: exit 4 with the candidates. Use
  `--element`, `--exact` or `--nth`.
- The frontmost app does not change. Click is an accessibility press. Type
  focuses the field through accessibility and posts keys to the browser
  process, so React or Lexical editors see real input.
- Type checks itself. The focused element must be the field (else exit 3,
  nothing typed). The same element (identity, not label) and the front window are re-checked every 16 characters and before Enter, and
  on a change typing stops and reports how many characters went out. The tab
  must still be selected with the same title and URL.
- Type makes the tab's window the browser's key window. If the browser is in
  front and the user is in another of its windows, it refuses unless you pass
  `--allow-focus`.
- A newline in `--text` is Return (it can send a chat message early). It is
  refused unless you pass `--allow-newline`. Use `--enter` at the end.
- Windows: the page is driven while the browser stays behind, also when other
  windows cover it completely; the person can keep typing in their own window.
  Plain fields and textareas get `--text` as their new value. Rich editors
  (chat boxes) get it as key presses at the caret; what is already there stays.
  `--enter` and rich editors are refused while another window of the same browser
  is in front. Page commands refuse a minimised window: restore it first, it can
  stay behind. `tab list` and `tab close` work on a minimised Chrome window; for
  Edge, `tab list` names the window whose tabs it cannot see.
- Windows: an element accessibility cannot press needs `--allow-focus` (it
  raises the window and clicks with the mouse).
- Page commands never switch tabs or raise windows; `tab open` is background by default; only `tab focus` brings a tab forward. A page command aimed at a tab its window is not showing is refused (exit 3): run `aos tab focus` on it first, or pass `--focus` to let that command switch to it. `tab list` is read-only.
- `watch tab` prints `{"event":"tab","tab":ID,"added":[...]}` for new lines
  only. Text present at start is the baseline. Reordering, live clocks and
  field contents are not news. Blocks: use `--match` + `--timeout` or `--max`.
  Interval is 1 s by default and at minimum. Navigating the tab reports the new
  page as added text. If the tab closes, it exits 3.
- A public page that needs no login and no JavaScript does not need a tab:
  `aos watch url <url> --match=...` polls it over HTTP with no browser.
- `watch tab` exits 0 when its condition is met and 3 on `--timeout` or when
  the tab closes. The command never alerts or acts: chain the next step with
  `&&` (the agent decides what "then" means).
- `--reload=<dur>` (at least 10s, plus up to 10% random jitter) presses the
  browser's own Reload / Refresh toolbar button through accessibility, waits
  for the page to stop changing, then compares. No key is sent and the window
  is not raised. Only the selected tab is reloaded; if the user switched tabs
  the reload waits.
- `--gone=<text>` exits 0 (printing `{"gone":...}`) when no line matches; if
  the text is not there at start it exits at once. An empty page (mid-load)
  does not count as gone.
- `--near=<anchor>` narrows the comparison to the anchor line and the 5 lines
  on each side, in reading order (the page reader has no selectors). While the
  anchor is missing, ticks are skipped.
- There is no `--enabled`: the page reader does not report disabled state.
  Wait for the button's text instead, or for a "disabled" hint to be `--gone`.
- Chromium: aos turns on `AXEnhancedUserInterface` only when the page is
  missing, and turns it off again when the command ends.
- macOS: Chrome family and Safari. Windows: Edge/Chrome through UI Automation. Linux: not supported yet (exit 2).

## Accessibility close is best-effort

It selects the tab, re-checks that the tab's window is frontmost right
before pressing the shortcut (no key is sent otherwise), and reports success
only when the window's tab count dropped. A window that jumps in front in
between can still receive the key.

## Errors

- Exit 3: no tab matched (`focus`, `close`, `send`). List again. For the
  page commands: no element matched, or the page changed under a ref.
- Exit 4: `close` / `send` matched several tabs, or `tab type` / `tab click`
  matched several elements; the message lists them. Use
  `--id` or `--exact`. (`focus` takes the selected match, else the first.)
- Stale ids: index ids (Safari, iTerm2, Terminal) shift when an earlier tab
  closes, and Ghostty reuses tab ids. `--expect-title=<substring>` on
  `close` / `send` refuses (exit 3) unless the tab there still has that title.
- `macOS blocked aos from controlling <App> (Automation permission)`: the first
  call to each app shows a macOS prompt; if it was denied, turn it on in System
  Settings > Privacy & Security > Automation, or `tccutil reset AppleEvents`.
- `<App> tabs cannot receive input`: browsers have no input channel. Focus the
  tab and use `aos key type` / `aos key press`.

## Windows Terminal tabs (Windows)

`aos tab list --app=WindowsTerminal` lists every WT window and tab with its
title, index, active flag, **pid** (the tab's shell) and **cwd**. WT runs all
its windows in one process and starts each tab's shell as its own child, so a
tab is matched to a shell by its console title (`match: "title"`), else by
creation order (`match: "order"`, a best guess). Tabs that aos opens with
`--title` always match by title.

```bash
aos tab open --app=WindowsTerminal --wt-window=agents --title=build --cwd=C:\src
aos tab type --title=build --text="npm test" --enter     # into that tab's shell, window in the background
aos key type --tab=build "dir\n"                         # same, by tab title / index / id
aos tab send --id=uia:2885760:2 --key=ctrl+c             # chords with modifiers work
aos tab read --title=build                               # its screen (console buffer), selected or not
aos tab focus --title=build                              # select in place; --raise brings the window forward
aos tab close --title=build                              # ends the shell (exit 0); WT closes the tab
```

Input goes into the tab's console input buffer (AttachConsole +
WriteConsoleInputW) and reading comes from its screen buffer, so neither needs
the tab to be selected or the window to be in front.