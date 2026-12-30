# ADR 0009: `aos browser-ext`, scripts in the person's own browser through a bundled extension

- Status: **Accepted** (owner, 2026-12-14; tracking issue #150, automatic Linux install #149)
- Date: 2026-12-14

## Context

`aos tab` drives browsers through accessibility only: it reads, clicks and
types, but cannot run JavaScript in a page or reach what the accessibility
tree does not show. Agents need that in the **real** browser, with its real
sessions. Automation builds and a debugging port are refused: sites detect
them, and Chrome 136 and later ignore the port for the everyday profile.

A browser lets nobody but an extension in. An extension cannot be installed
silently on macOS and Windows outside a managed fleet, and it should not be:
this one can run scripts where the person is signed in.

## Decision

A built-in command group, `aos browser-ext`, and an extension inside the aos
binary. No separate program, no service to manage. `aos tab` stays as it is:
accessibility only, nothing to install.

```
aos browser-ext exec --file x.js
        │ HTTP, bearer token
        ▼
aos browser-ext server      127.0.0.1, started by the first command, ends after 300 s idle
        ▲ WebSocket, opened by the browser; both sides prove the token
        │
extension service worker    one per browser profile
        ├─ chrome.userScripts.execute, world MAIN ──► the page: runs the script, returns its value
        └─ port ◄── relay (extension's world) ◄── DOM events, random name ◄── the page: emit(value)
```

### Commands

`install`, `uninstall`, `status`, `tabs`, `open`, `exec`,
`listen`, `unlisten`, `recipes`, and a hidden `server`. No `click`, `type`,
`get` or `cookies`: each is a one-line script, the common ones are recipes,
and `aos tab` already clicks and types. Exit codes follow `aos tab` (3 not
found or timed out, 4 ambiguous); 6 is new and means a person is needed.

### What is reused

The command is registered like every built-in group, so help, the generated
skill index, MCP tools, host routing and telemetry come with it. A recipe is a
`.js` file with the `aos:key=value` header that plugins use, read by the same
code, and as with plugins an own one never shadows a shipped one. The external
plugin mechanism itself is not used: it needs a second executable.

### Scripts

- Scripts run only in the page's own world (MAIN), as a userscript does. The
  extension's own, isolated world is not offered.
- A script is one expression or the body of an async function. It is compiled
  as a function and then called, so `await` and `return` work, nothing leaks
  into the page's scope, and compile errors, exceptions and rejections all come
  back as errors. `userScripts.execute` itself reports every one of them as
  `null`.
- Trying the wrong form makes the page's `error` event fire, which sites
  report to their error trackers. aos therefore decides the form before it
  asks, and only tries both when it cannot tell.
- When the tab goes to another page the browser leaves the call open for ever.
  The extension watches for that and answers `navigated`.

### What a page's security policy does

Measured (test/browserext) in Chromium 145, Chrome 158 and Canary 161, Brave 150:

| page | the script | what it does in the page |
|---|---|---|
| `script-src 'none'` / `'self'` | runs | `eval` is refused |
| `connect-src 'none'` | runs | `fetch` is refused |
| `require-trusted-types-for 'script'` | runs | `innerHTML = text` is refused |
| `sandbox allow-scripts` | runs | |
| `sandbox` | **does not run**, error `blocked` | |
| `chrome://`, extension store | **does not run**, error `forbidden` | |

So this is no way around a policy, and it does not work on every page.

### Listeners

`listen` runs a script that gets `emit`, `input` and an `AbortSignal`, and
streams a JSON line per event. A relay in the extension's world carries the
events; the two talk through DOM events with a random name that is used once.
Nothing is in a page that did not get a listener. A listener ends, and the page
is cleaned up, when: the command ends or is killed, `unlisten`, the tab closes,
the page is left (also into the Back cache), the server or the browser goes
away. `--follow` starts it again in the tab's next page. A reader that is too
slow is told how many events it missed.

### The server

- Started by the first command that needs it, as the same binary, detached. A
  lock file decides between two first commands. `status` never
  start it.
- Ends after 300 s (`browser-ext-idle`, `AOS_BROWSER_EXT_IDLE`; 0 is never)
  without a request or an open listener. Connections, heartbeats and status
  checks do not count, or a connected browser would keep it up for ever.
- The browser comes back by itself. Since v0.26.0 the extension backs off: it
  tries after 3, 6, 12 and 30 s and then once a minute, and when the person uses
  the browser. Between attempts the browser can stop its worker: with no server it
  ran 120 of 240 s in Chromium 145, where the old alarm started it again every 30 s.
  The price is the first command after a long pause: 22 and 32 s measured, a minute
  at most. A command waits for a known profile as long as that, and says so.
- It does not wait for a profile whose browser is closed (by the lock on its data
  folder), that did not come during the last server's first 65 s, or that connects
  only by hand, or that went away more than 10 s ago. So an answer never depends on
  which one is back first. A browser with a data folder of its own cannot be seen
  closed after the server restarted; it is waited for once.
- The toolbar popup has Connect now, Connect only when I click, and a name.
- **The name is the only identity** (owner, 2026-12-30). One folder is loaded into any
  browser and profile, and `--name` picks one. Until v0.25.0 `install` took a browser
  and a profile, and a setup page told the extension which one it was in; the first
  try by hand put one profile's label on another. aos therefore no longer lists
  profiles and no longer starts a closed browser: it cannot know the profile.
- Port 14330, or a free one. The address and the token are written to
  `config.json` in the unpacked extension's folder, where the extension reads
  them before each attempt.
- A newer aos replaces an idle older server, refreshes the unpacked extension,
  and tells a browser that runs the old one to reload it.

### Dispatch

`internal/appbridge` matches requests to connected instances and answers to
requests. An instance says what app it is, what it can do, and has labels
(a name) to pick it by. Nothing in it is about browsers, so an add-on
for VS Code, Word, Outlook or Blender could connect the same way. None is
planned here, and there is no framework for them.

### Setup

`install` unpacks the extension to `~/.config/aos/browser-ext/extension`, prints
that folder and the steps, and waits for a browser it does not know yet. The
person turns on Developer mode, loads the folder, gives the browser a name on the
page that opens, and turns on "Allow user scripts". aos does not touch
preferences and does not click these switches. A separate browser profile with the
extension in it has only what an agent should reach.

## Security

This runs scripts in pages where the person is signed in, so:

- Only `127.0.0.1`. The `Host` header is checked (DNS rebinding), requests with
  an `Origin` are refused, and the WebSocket accepts only the extension's.
- The token is 256 random bits in files only the user can read. The extension
  and the server prove to each other that they have it without sending it; the
  command line checks the server in the same way before it sends it. Another
  program, or another user, on the port gets nothing and cannot drive the
  browser.
- The extension declares no web-accessible files and nothing connectable, so
  pages cannot read the token or talk to it. What a page sends is only ever
  data for a listener that was asked for.
- Programs that run as the same user can read the token. They can also start
  `aos`, or read the browser's files.
- **Over an SSH socket and MCP**, `exec` is available like `tab click` is: who
  may use that connection may run scripts in the person's browser. That is the
  existing trust in a forwarded host socket, and it now reaches further.
  In MCP the group is **on by default**, like every other; a
  `serve mcp --groups=...` list without `browser-ext` leaves it out. Nothing
  works before a person has loaded the extension and allowed user scripts.

## Platforms and host (required)

1. **macOS:** browsers in `/Applications`, started with `open`.
   **Windows:** browsers in Program Files and `%LOCALAPPDATA%`; the server is a
   detached process without a console or inherited handles, the lock is
   `LockFileEx`. No PowerShell, no registry.
   **Linux:** the same manual setup works. Automatic installation is #149.
2. **Host side:** `windows-host` (`"browser-ext": true` in `hostTable`): the
   browser is on the person's screen. Over SSH it is the laptop's browser;
   `listen` is refused there because the socket carries no streams.
3. **From WSL:** `aos browser-ext exec --file=x.js` runs through `aos.exe`
   against the Windows browsers, with the path translated by `wslpath`
   (`--file x.js` too); stdin and output pass through.

### Verified and not

Verified on 2026-12-14 by `test/browserext`, against local test pages in
throwaway profiles, headless. The harness loads the extension through the
debugging pipe and turns on Developer mode and "Allow user scripts" itself,
**in those profiles only**; the product never does.

| | result |
|---|---|
| macOS arm64: Chromium 145, Chrome 158, Chrome Canary 161, Brave 150 | all live tests pass |
| Linux arm64: Chromium 156 in a container | all live tests pass |
| macOS arm64: Chromium 145 through Playwright (`test/browserext/playwright`, test harness only) | 18 of 18 pass, and again three times over |
| waking after 35 to 93 s without a server | passes on Chrome 158; not run elsewhere |
| sign-in kept across a browser restart | a test cookie on a local page; only Chromium 145 also kept the test's extension, the others drop one loaded through the debugging pipe, so the test loads it again |
| server, commands, WSL and SSH argument handling | unit tests on macOS, with a stand-in for the extension |
| the real `aos` with its detached server: four first commands at once, idle stop, uninstall | `TestServerProcess` on macOS |
| Windows amd64 and arm64 | **compiles and passes `go vet` only; nothing was run** (the test PC was offline). `test/windows/browserext.cmd` is ready |

The Playwright tests need no private API for "Allow user scripts": they click
the switch on `chrome://extensions` in a dummy profile, where the extension was
loaded with `--load-extension`. There, extension, switch and sign-in all
survived a browser restart.

Not tested: a person doing the setup by hand (Load unpacked, Allow user
scripts) in an everyday profile; a hand-loaded extension after a browser
restart; `install` and `open` starting a browser; a visible browser; Edge and
Vivaldi; any browser on Windows; a real WSL or SSH session.

## Consequences

- One dependency more: `github.com/coder/websocket` (ISC, itself without
  dependencies).
- A person has to act once per profile, and again if they turn Developer mode
  off: the browser then disables extensions loaded from a folder.
- Browsers show a notice about such extensions now and then.
- The extension's worker looks for the server while the browser runs, at most
  once a minute after a while.
- `exec --timeout` stops waiting; it cannot stop the script.
- Top-level pages only, no frames.

## Alternatives considered

- **Native messaging** (an earlier draft, commit 58d8610): the browser starts
  aos, so there is no port. It needs a manifest registered with every browser
  (the registry on Windows), and each profile has its own host process.
- **`chrome.scripting` with `eval`**: refused by most sites' policies.
- **`chrome.debugger`**: works around policies, and shows a banner in every
  window. Not wanted.
- **The extension store**: one click instead of three steps, but a review for an
  extension whose purpose is running arbitrary scripts. Can come later.
- **The owner's Chromium build**: not a browser people already use.
