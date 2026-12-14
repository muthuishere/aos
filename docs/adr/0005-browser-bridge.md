# ADR 0005: `aos browser`, an extension bridge to run scripts in a real browser

- Status: **Proposed** (design in discussion, not final; tracking issue #150, Linux #149)
- Date: 2026-12-14

## Context

`aos tab` drives browsers through accessibility only: it reads, clicks and
types, but cannot run JavaScript in a page or reach what the accessibility
tree does not show. Agents need to run scripts inside pages of a **real**
browser (Chrome, Edge, Brave, any Chromium browser, later Firefox) with real
logged-in sessions. Automation builds (Playwright, Chrome for Testing) are
refused: sites detect and block them.

`aos tab` stays as it is. `aos browser` is a new, separate group.

## Decision (current draft)

```
aos browser eval --file x.js ──► aos browser server (127.0.0.1, WebSocket, token)
                                       ▲  │
                     extension connects│  │ requests / results / events
                                       │  ▼
                              extension background (service worker)
                                 │ chrome.userScripts.execute (world MAIN)  ← script text or file content
                                 │ runtime.onUserScriptMessage              ← events
                                 ▼
   tab (only when events are asked for): relay (USER_SCRIPT world) ⇄ DOM CustomEvents ⇄ agent (MAIN world)
```

- **Real browser + profile.** A new "aos" profile, or an existing one: what
  matters is that aos knows the profile's folder and can open the browser with it.
- **Extension, set up by hand once** on macOS and Windows. aos opens the right
  pages and guides the person: Developer mode, Load unpacked, "Allow user
  scripts". No admin rights needed.
- **Local aos server** on `127.0.0.1`. A token is generated automatically and
  stored in one place that both the server and the extension read. The server
  refuses connections without the token and any Origin other than the aos
  extension's. Any `aos browser ...` command starts the server, and the
  browser profile, when they are not running.
- **Many browsers and profiles at once.** Each connection says which browser
  and profile it is; `--browser` / `--profile` pick one when several are connected.
- **Scripts run in the page context, on every site.** `aos browser eval
  "<js>"`, `--file x.js` or `-` for stdin: aos sends the content, and the
  extension runs it with `chrome.userScripts.execute` in world MAIN, which the
  page's CSP does not block. The last statement's value (promises awaited)
  or the error comes back.
- **Events only on request.** `aos browser events` injects a relay and an
  agent into that tab; they talk through DOM CustomEvents, then extension
  messaging, then the server. Nothing is injected into every page. Commands
  only flow from aos to the page; nothing a page sends is taken as a command.
- **Recipes.** Named scripts for common jobs (links, tables as JSON, form
  fields, fill a form, article text). Users and agents add their own `.js`
  files.
- **Skill page** for agents: the flow, the recipes, `browser` versus `tab`.

Commands (draft):

```
aos browser list | install | uninstall | status | serve
aos browser tabs | open <url> | navigate | reload | back | forward | close | activate
aos browser eval <js> | --file f.js | -      [--tab ID|text] [--browser B] [--profile P] [--json]
aos browser run <recipe> [args] · recipes
aos browser get url|title|html|text|links|cookies [--selector css]
aos browser click <css> | type <css> <text> [--enter] | wait <css>
aos browser screenshot [--out f.png] [--full]
aos browser events [--type load,console,error,click,input]
```

## Platforms and host (required)

1. **macOS and Windows:** first version. Extension set up by hand once; the
   server is plain Go (no PowerShell on Windows).
   **Linux:** fully automatic install (root, headless) is tracked in #149.
2. **Host side:** `windows-host` (`"browser": true` in `hostTable`): the
   browser is on the person's screen.
3. **From WSL:** `aos browser ...` runs through `aos.exe` against the Windows
   browsers; `--file` and `--out` paths are translated with `wslpath`.

## Open

- Reuse the owner's existing Chromium bridge instead of starting over.
- Adding browsers that are not on the list; a Firefox build.
- The first recipe set; whether `events` is in v1.

## History

An earlier draft used native messaging (the browser starts aos as its host);
its extension and framing code are in commit 58d8610.
