# ADR 0005: `aos browser`, a browser bridge that runs scripts in the page

- Status: **Proposed** (design under review; open questions at the end)
- Date: 2026-12-14

## Context

`aos tab` drives browsers through accessibility only: it can read, click and
type, but it cannot run JavaScript in a page, read cookies, or reach anything
the accessibility tree does not show. We want a separate group that runs a
script in the page's own context on any site and returns its result, plus
tab control, screenshots and raw DevTools Protocol access.

## Decision

A Manifest V3 extension (shipped inside the aos binary) plus native messaging:

```
aos browser eval "document.title"
   │  JSON over a local socket (<cache>/aos/browser/<pid>.sock, owner-only)
   ▼
aos   native messaging host, started by the browser itself (one per profile)
   │  native messaging (stdin/stdout)
   ▼
aos extension (MV3)  ──►  page: run in page context (MAIN world), return the result
```

- No daemon and no TCP port: the browser starts `aos chrome-extension://<id>/`
  when the extension loads, and it exits with the browser. The host manifest
  allows only the extension's fixed id (pinned by the public key in
  `manifest.json`).
- Script on every site, tried in order:
  1. `chrome.userScripts.execute`, world MAIN: not bound by the page's CSP
     (Chrome/Edge 135+, after the one-time "Allow user scripts" toggle).
  2. `scripting.executeScript` in MAIN, then `eval`: works where the CSP allows eval.
  3. `chrome.debugger` `Runtime.evaluate`: works everywhere, top-level `await`;
     shows the "debugging this browser" bar while attached.
  `--via userscripts|scripting|debugger` forces one. The result is the last
  statement's value, promises awaited, serialized to JSON (DOM nodes as HTML).
  `chrome://`, `edge://` and the extension stores can never be scripted.

Commands:

```
aos browser install [--browser chrome|edge|brave|chromium]
aos browser uninstall
aos browser status [--json]
aos browser tabs [--json]
aos browser eval <js> | --file f.js | -  [--tab ID|text] [--browser B] [--via ...] [--json]
aos browser get url|title|html|text|links|selection|value|cookies [--selector css]
aos browser click <css> · type <css> <text> [--enter] [--clear] · wait <css> [--timeout]
aos browser open <url> · navigate <url> · reload · back · forward · close · activate
aos browser screenshot [--out f.png] [--full]
aos browser cdp <Method> [json]
```

Install: aos writes the extension folder and registers the native host.
Browsers refuse silent installs of extensions that are not in a store, so the
person loads the folder once (`chrome://extensions`, Developer mode, Load
unpacked). Later `install` / `aos update` reload it in place. Publishing to the
Chrome Web Store and Edge Add-ons would remove the manual step.

## Platforms and host (required)

1. **macOS:** host manifest in `~/Library/Application Support/<browser>/NativeMessagingHosts/`.
   **Windows:** manifest file plus `HKCU\Software\<vendor>\<browser>\NativeMessagingHosts\com.muthuishere.aos`
   (written with `x/sys/windows/registry`, no PowerShell); AF_UNIX socket under `%LocalAppData%`.
   **Linux:** `~/.config/<browser>/NativeMessagingHosts/`.
   Chrome, Edge, Brave, Chromium. Firefox and Safari: not in this ADR.
2. **Host side:** `windows-host` (`"browser": true` in `hostTable`): the
   browser is on the person's screen.
3. **From WSL:** `aos browser eval ...` runs through `aos.exe` against the
   Windows browser; `--out` and `--file` paths are translated with `wslpath`.

## Consequences

Full scripting and DevTools access to the person's browser, for any process
that can reach the per-user socket: the same trust as running `aos` itself.

## Open questions

1. Order: user scripts first, debugger as the fallback (proposed), or debugger first?
2. Firefox later?
3. Verb name: `eval`, `script` or `run`?
4. Is owner-only socket access enough?
