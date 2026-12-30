# Automating the UI: the visual loop

Contents:

- Open a terminal and run a command in it
- Sharing the screen
- Windows: how each kind of app is reached without focus
- Menu bar commands (macOS)
- Shortcuts (macOS)

screenshot → read the pixel → click / type → screenshot again.

```bash
aos capture screenshot --app=Chrome --out=/tmp/c.png   # prints the captured rect WxH+X+Y
aos capture screenshot --monitor=2 --out=/tmp/m2.png
aos capture screenshot --region=100,100,800,600 --out=/tmp/r.png
aos capture text --region=100,100,800,400 [--monitor=2] [--json]   # OCR an area; a window: window text --source=ocr
aos capture qr [file.png] [--region=x,y,w,h] [--monitor=2] [--json]   # decode QR codes from a file or the screen
aos color at 640 400 [--json]      # #1E1E1E  rgb(30, 30, 30): one pixel, global points
aos color pick --delay=3           # the color under the pointer after 3 s
aos mouse move 400 300 · aos mouse click 400 300 --double · aos mouse click --button=right
aos mouse position                                      # x y
aos key type "hello" --app=TextEdit --verify           # focus-free + read back: see below
aos key press enter --app=TextEdit                      # posted to the app, no focus change
aos mouse click --app=Calculator --find=7 --role=button # AXPress / UIA Invoke: no pointer, no focus
aos launch Terminal --wait                              # start an app and wait for its window
aos launch Slack --or-focus                             # raise its open window, else launch it
aos window desktop                                      # show desktop (toggle)
aos app hide-others                                     # hide everything but the frontmost app
aos app quit-all --except=Slack --yes                   # quits the person's apps: ask them first; never quits aos's own terminal
aos app list --filter=code --json                       # resolve a fuzzy name to the real app (name, id, path; * = running)
aos window wait Chrome --timeout=5000                   # ms
```

- **Point normalization:** every capture is resampled so 1 image pixel = 1
  global point (retina-safe). Global click point = capture origin + pixel.
- **Always name the target:** pass `--app`/`--title` to `key type` / `key press`.
  The person may be typing on another monitor while you work, so input to a
  named window never goes through OS focus: macOS posts the keys to that
  app's process (CGEventPostToPid, after making the window the app's key
  window without activating it); Windows posts WM_CHAR / WM_KEYDOWN to the
  window's focused text control. Their focus, keyboard and pointer are not
  touched. Without a target, keys go to whatever is frontmost — avoid.
- **`--verify`** reads the target's focused text field afterwards (AX value
  on macOS, WM_GETTEXT on Windows) and exits 1 unless the text arrived; it
  refuses to type at all when the window has no readable text field. Use it
  when the outcome matters — it is the check, not a screenshot.
- **`--focus`** forces the old path: focus the window, wait until it reports
  focused, type real keystrokes, then hand focus back. aos takes it on its
  own only where posting is known not to work, and says so (`focus (reason)`
  / `--json` `Route`/`Reason`):
  - macOS Chromium-family browsers (Chrome, Edge, Brave, Arc, Vivaldi,
    Opera) ignore posted keys; Electron apps may too — use `--verify`, and
    `--focus` if it fails.
  - Windows: UWP/WinUI apps (Calculator, apps hosted in
    ApplicationFrameHost) have no Win32 control to post to; chords with
    ctrl/alt/shift/win cannot be posted (the app reads modifiers from the real
    keyboard). Typing posts only to text controls (Edit, RichEdit, Notepad,
    Scintilla); other windows fail loud with a `--focus` hint.
  - Posted keys go to the app's key window: on macOS aos makes the matched
    window key inside its app first and refuses if it cannot.
- **Waiting for the person:** a command that does need the focus or the pointer
  waits until they have not touched the keyboard or mouse for 5 s, for up to 60 s
  (`AOS_POLITE_WAIT`), and hands both back afterwards. Then it gives up with exit 5.
  `--force` or `AOS_FOCUS=allow` skips the wait: only when they asked for it.
  `aos obs focus` lists who took the focus.
- **`mouse click --app --find`** presses the found element through
  accessibility (AXPress / UI Automation Invoke): no pointer move, no focus.
  It searches the accessibility tree only (OCR would raise the window); add
  `--focus` to fall back to raising the window and clicking with the pointer.
- Prefer `aos find` over reading pixels when the target has a name (a button,
  a menu, a phrase): it returns exact bounds and a Center to click.

## Open a terminal and run a command in it

```bash
# macOS (Terminal; Ghostty / iTerm / "Visual Studio Code" work the same by app name)
aos launch Terminal --wait
aos key press cmd+n --app=Terminal        # optional: a fresh window (launch reuses a running app)
aos key type 'npm test' --app=Terminal
aos key press enter --app=Terminal
# Windows
aos launch WindowsTerminal --wait
aos key type 'dir' --app=WindowsTerminal
aos key press enter --app=WindowsTerminal
```

Check it ran: `aos find --app=Terminal --text="<expected word>" --source=ocr`
(exit 0 = on screen) or `aos capture screenshot --app=Terminal`.
If you only need the output, not a visible terminal, use `aos exec capture -- <cmd>`.

## Sharing the screen

`aos remote share [--monitor=N]` streams the screen and forwards mouse/keyboard
on the **LAN** only and needs no confirmation. aos has no public tunnel. If the
human wants a public link (`windowctl remote --tunnel`, a `*.trycloudflare.com`
URL anyone with the link can drive), say plainly that it puts desktop control on
the public internet and get an explicit "yes" first, every time.

## Windows: how each kind of app is reached without focus

| app | type (`key type --app/--title`) | click (`mouse click --find`) | read (`window text`) |
|---|---|---|---|
| Windows Terminal, conhost (cmd, PowerShell) | the shell's console input buffer (AttachConsole + WriteConsoleInputW, in a helper process); `key press` sends chords **with** modifiers (ctrl+c) | n/a | console screen buffer (ReadConsoleOutputCharacterW) |
| Classic Win32 / WinForms, Notepad (RichEditD2DPT) | EM_REPLACESEL into the edit control (inserts at the caret, replaces a selection, like typing) | UIA Invoke (Win32 buttons) | UIA TextPattern, then ValuePattern, then the name |
| UIA apps (WinUI, WPF, Settings, Calculator, Explorer) | UIA ValuePattern / LegacyIAccessible SetValue on an editable element (appends to the value); no editable element = refused | Invoke, Toggle, SelectionItem, ExpandCollapse, DoDefaultAction, found in the window's own tree (works when covered) | UIA |
| Edge / Chrome page (`tab type`, `tab click`) | LegacyIAccessible SetValue for plain fields, real key events for rich editors and `--enter`. The browser never comes to the front and the person's own typing is not interrupted | `tab click` (LegacyIAccessible press) | `tab read`, also when the window is completely covered |
| Chrome, Edge, VS Code (Chromium/Electron) | browser UI (address bar) via LegacyIAccessible SetValue, which leaves the window behind; page inputs only when renderer accessibility is on (`--force-renderer-accessibility`); the page itself: `tab type` | UIA, same limits | UIA; `tab read` for the page |

| Calculator and other UWP apps | refused (no editable field), then the foreground fallback | LegacyIAccessible.DoDefaultAction first: Invoke brings a UWP app to the front on its first press, DoDefaultAction does not | UIA |
| Paint | n/a | ignores posted mouse messages (WinUI input): uses the foreground fallback | UIA |

When no focus-free route works, aos takes the foreground (SetForegroundWindow +
SendInput) for the moment it needs, after the polite wait, and hands the front
window and the pointer back. It never calls UIA SetFocus.

## Menu bar commands (macOS)

```bash
aos menu list --app=Preview --filter=export [--json]   # "File > Export as PDF…"; frontmost app by default
aos menu run "File > Export as PDF…" --app=Preview    # exact path, or a unique substring; ambiguous is refused
```

Runs any menu command by name through accessibility (AXPress), without opening the menu. It acts on the person's app, so confirm first. Windows and Linux exit 2.

## Shortcuts (macOS)

```bash
aos shortcuts list [--folder=Work] [--json]
aos shortcuts run "Resize Image" --input=~/Desktop/photo.jpg   # or --text="…"; prints the shortcut's output
```

Run the person's own automations instead of re-building them with clicks. Windows and Linux exit 2.