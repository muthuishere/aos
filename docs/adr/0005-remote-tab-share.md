# ADR 0005: `aos remote tab` shares one browser tab, not the desktop

- Status: **Proposed**
- Date: 2026-12-14

## Context

`aos remote share` gives a LAN link to the whole screen and to the mouse
and keyboard. People also want to hand over one web page (a dashboard, a
form, a doc) without showing the rest of the machine or the other tabs.
Cropping the screen share to a rectangle is not enough. A window dragged
over the browser would be streamed, the tab strip lists every other tab,
and one click outside the rectangle reaches any app on the desktop.

What already exists: the `remote` server in `internal/engine/remote.go`
(MJPEG stream, token in the URL, `remote.json` / `AOS_REMOTE_KEY`), and the
`tab` group, which resolves a browser tab to its window and reads the page
through accessibility (`tab read`, `resolvePageTab`).

## Decision

1. A new command, `aos remote tab (--id | --url | --title) [--app]
   [--view-only] [--port] [--fps] [--key]`. It blocks until Ctrl-C, like
   `remote share`, with the same key rules, and `remote url` reports it
   from `remote-tab-state.json`.
2. The engine's remote server takes an optional `RemoteView`. With a view
   it never captures a monitor and never sends input itself. Frames and
   input go through the view. `/monitors` reports only the view's own frame
   at 0,0, and `/state` says live or paused and why.
3. The tab view:
   - **Pixels:** only the page area of the tab (the AXWebArea on macOS, the
     UIA Document element on Windows), clipped to the window, captured from
     that window alone. Windows that cover the browser are never in a
     frame.
   - **Which tab:** every second a watcher checks that the tab is the one
     its window shows and where its page is. Every frame is checked against
     the window's title before and after it is taken. A tab switch
     retitles the window, so a frame taken across the switch is thrown
     away. When paused, the stream holds the shared tab's last frame. The
     reason the viewer sees never names another tab.
   - **Input:** coordinates are relative to the page and refused outside
     it. Left clicks (single, double), text (at most 512 characters) and
     these keys are allowed: named editing keys (enter, tab, esc, arrows,
     home/end, page keys, backspace/delete, space) alone or with shift, and
     cmd/ctrl (+shift) with a, c, v, x, z, y, sent with the host's own
     command key. Refused: right click (a context menu offers "open in new
     tab"), pointer moves, alt, function keys, and every other shortcut (no
     ctrl+t / w / l / tab). Before anything is sent, the browser window is
     raised and confirmed frontmost, and the title is checked again.
   - `--view-only` refuses all input (HTTP 403).

## Platforms and host (required)

1. **macOS:** `CGWindowListCreateImage` with
   `kCGWindowListOptionIncludingWindow` and the window's id, for the page
   rect (Screen Recording). The page rect is the `AXWebArea`'s
   AXPosition / AXSize (Accessibility; `WebPrepare` makes Chromium show it,
   as `tab read` does). Input is the existing CGEvent click / text / chord
   after `FocusWindowNoInput`.
   **Windows:** `PrintWindow(hwnd, PW_RENDERFULLCONTENT)` into a DIB,
   cropped to the page. The page rect is the BoundingRectangle of the
   shown tab's UIA Document. A covered Chromium window is kept painting
   with the same wake used by `tab read`, released on exit. Input is the
   existing SendInput after `FocusWindowNoInput`. No PowerShell.
   **Linux:** not offered (`Platforms: darwin, windows`). There is no
   single-window capture or page locator in the Linux adapter, and
   `engine.CaptureWindowRect` returns `ErrWindowCaptureUnsupported`.
2. **Host side:** `windows-host`. It falls under the `remote` group entry
   in `hostTable`, like `remote share`.
   - Under WSL: it runs on the Windows desktop through `aos.exe`.
   - Over SSH: refused with a reason, because the forwarded socket carries
     no blocking command. Run it on the machine with the screen.
3. **From WSL:** `aos remote tab --url=example.com` runs `aos.exe` on
   Windows and prints the Windows machine's LAN URL. Ctrl-C in the WSL
   terminal revokes it.

## Consequences

- A tab can be handed over without the desktop. The share fails closed:
  any doubt about which tab is showing pauses it.
- Control raises the browser window while a viewer acts. That is honest
  (real input needs it) but it interrupts the person if they are typing
  elsewhere. `--view-only` avoids it.
- Popups the page opens as separate windows (native `<select>` lists,
  dialogs, the omnibox dropdown) are not in the frame. A link that opens a
  new tab pauses the share, because the shared tab is no longer showing.
- A window marked always-on-top that covers the page can still take a
  click (the browser is raised, but not above topmost windows).
- A page whose title changes every second (a timer) pauses for up to a
  second at each change.

## Alternatives considered

- **Crop `remote share` to the window rect.** Streams whatever covers the
  browser and lets a click land on any app. Rejected.
- **Chrome DevTools Protocol (screencast, input).** Exact and focus-free,
  but needs the browser started with a debugging port. That debugging
  endpoint is a far bigger hole than this share, and aos stays
  accessibility-only.
- **Focus-free input (AX press / posted keys, as `tab click` / `tab
  type`).** Works for buttons and fields, not for arbitrary points on a
  page (canvas, maps, text selection). It can come later as an option for
  view-mostly shares.
