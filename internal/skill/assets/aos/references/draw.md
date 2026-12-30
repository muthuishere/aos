# aos draw: point at things on the human's screen

Contents:

- Text labels and subtitles (no arrow)
- Speech bubbles (a callout with a tail)
- Pictures and SVG on screen
- Look
- Recipe: verified pointing
- Recipe: hide something before a screenshot or recording
- Rules

When the human must do something themselves (click Allow, pick a menu item),
draw a big arrow with a sign instead of describing where to look. Click-through,
never steals focus, ends by itself, needs no admin rights and no macOS
permission. macOS and Windows. On Linux it draws on X11 or XWayland (needs
`DISPLAY`), without the animation; `draw cover` is not built there.

```bash
aos draw --at=760,500 --text="Click Allow"                   # point; blocks 8 s
aos draw --rect=900,300,200,60 --style=box --text="This field"
aos draw --app="System Settings" --text="This window"        # boxes the window
aos draw --mouse --style=ring --text="You are here"
aos draw --at=400,300 --monitor=2 --text="..."               # relative to monitor 2
aos draw --at=X,Y --text="..." --detach --json               # returns at once (300 s)
aos draw stop                                                 # remove every detached drawing
aos draw --at=X,Y --text="..." --preview=/tmp/out.png --json # render only, show nothing
```

By text, no coordinates:

```bash
aos draw --app="System Settings" --find=Allow --role=button --text="Click Allow"
aos draw --app=Notepad --find=File --role=menuitem --style=ring --text="Menus"
```

`--find` uses the same search as `aos find` (`--source`, `--role`, `--exact`,
`--nth=N` for the n-th best). Exit 3 = not found, with the closest labels.

Exactly one target: `--at`, `--rect`, a window (`<app>`/`--app`/`--title`) or
`--mouse`. `--duration` is seconds (0 = until `draw stop`); default 8, or 300
with `--detach`. `--json` prints where it landed: `Tip`, `Sign`, `Monitor`,
`Surface`, `PixelScale`, and `Found` for `--find`.

## Text labels and subtitles (no arrow)

```sh
aos draw text "Step 2: pick a file" --app=Finder --position=top --color=amber
aos draw text "Done ✓" --monitor=2 --position=center --size=XL --color=green
aos draw text "Line one\nLine two" --rect=100,100,800,500 --position=bottom-right --bg=none --detach
aos subtitle show "Now I'm opening Safari" --app=Safari --position=bottom
aos subtitle show "step 1 of 3" --seconds=4 --wait
aos subtitle stop
```

- Container: `--app`/`--title` (inside that window), `--monitor=N` alone (that
  monitor; default = the monitor with focus), `--rect=x,y,w,h`, or
  `--at=x,y` / `--mouse` (the label sits on the `--position` side of the point).
- `--position=bottom-center` (default) `| top-center | center | left | right |
  top-left | top-right | bottom-left | bottom-right` (`top`/`bottom` = the
  `-center` ones) · `--margin=px|N%` · `--offset=dx,dy`.
- Look: `--color` (text colour) · `--bg=auto|none|<colour>` (auto = translucent
  contrasting pill) · `--size=S|M|L|XL` (subtitle also takes pixels) ·
  `--font` · `--font-scale` · `--weight=regular|bold` · `--align` ·
  `--max-width=px|N%` · `\n` for line breaks.
- Same lifecycle as arrows: `--duration` (subtitle: `--seconds`), `--detach`,
  `--preview=out.png`, fade + slide in (no pulse), click-through, never focused.
  `aos draw stop` ends everything; `aos subtitle stop` ends only captions, and a
  new caption replaces the previous one.
- Defaults follow the film/broadcast subtitle convention (Netflix/BBC
  title-safe): 8% of the container height off the bottom, 5% side safe area,
  lines at most 80% of the container width, at most 2 lines before the font
  shrinks. Subtitles: white on a translucent dark pill, font ~4.75% of the
  container height (18–64 pt); `draw text` defaults to size M.
- Defaults file: `"text": {...}` and `"subtitle": {...}` blocks in
  `~/.config/aos/draw.json` (keys color, bg, font, size, position,
  align, weight, margin, maxWidth).
- For arrow / ring / box, `--position` is the side the sign sits on (alias of
  `--from`).

## Speech bubbles (a callout with a tail)

`aos draw bubble "<text>"` shows a rounded card with a tail touching the target:
a window, text found in it, a point or a rect. The card sits on the side with
room (top first, then bottom, right, left) or on the side you ask for with
`--position=top|bottom|left|right`. Use it to explain, `draw` (arrow) to say
"click here".

```bash
aos draw bubble "Click Save to keep your changes" --app=Notepad --find=Save --detach
aos draw bubble "This is your cart" --at=1500,90 --position=bottom --detach
aos draw bubble "Your files live here" --app=Finder --position=right --color=#fef3c7
aos draw stop            # remove every detached drawing before the next step
```

`--color` is the bubble's fill (default white; text colour follows for contrast,
override with `--text-color`), `--size=S|M|L|XL`, `--max-width=<px|N%>` wraps long
text. Exit 3 when `--find` does not find the window or the text.

The person can press Esc to close every bubble on screen (exit 0, like the end of
`--duration`). The key is only read, so the app in front gets it too. Arrows, labels
and covers do not react to Esc.

## Pictures and SVG on screen

`aos draw image <file | ->` shows a PNG, JPEG, GIF, WebP or SVG on screen,
click-through and on top, like every drawing. The format is read from the bytes,
not the file name. Place it like a text label (`--app`, `--title`, `--monitor`,
`--rect`, `--at`, `--mouse`, `--position`, `--margin`, `--offset`) and size it with
`--width` / `--height` (px or N% of the place; one alone keeps the aspect). The
default is its natural size, shrunk to fit. `--opacity=0.5` fades it.

```bash
aos draw image logo.svg --position=top-right --width=160 --duration=10
aos draw image diagram.png --app=Keynote --width=60% --detach
aos draw image - --monitor=2 --position=center < chart.png    # stdin (not with --detach)
```

SVG is drawn from shapes, paths, gradients and strokes, crisp at any size. It has
no text, filters, masks, patterns or rounded `<rect rx>`: aos refuses an SVG that
uses them with a message naming the element, rather than draw it half. Convert
text to outlines, or put the words in a `draw bubble`. Under WSL, the path is
translated for the Windows host; over an SSH socket host, pipe the file with `-`.

## Look

`--style=arrow|ring|box` · `--shape=bend|straight|zigzag|spiral` · `--size=S|M|L|XL` ·
`--color=red|orange|amber|yellow|green|teal|blue|purple|pink|black|white|#RRGGBB` ·
`--text-color` · `--border=shadow|white-black|black` · `--corners=round|sharp` ·
`--from=auto|top-left|top|top-right|left|right|bottom-left|bottom|bottom-right` ·
`--font=<name|path>` · `--no-config`.

zigzag = urgent; spiral = impossible to miss; green = "yes, this one". Several
`--detach` drawings make numbered steps ("1. ...", "2. ..."); each new sign
keeps clear of the live ones.

Defaults: `~/.config/aos/draw.json` (`$AOS_CONFIG` overrides). If that file is
absent, the legacy `$WINDOWCTL_CONFIG` / `~/.config/windowctl/fontconfig.json`
is read instead.
`aos draw config` shows it, `aos draw config --init` creates it,
`aos draw fonts` lists font names.

`--detach` returns at once (default 300 s, or `--duration`); `aos draw stop`
ends every detached drawing. Nothing else needs to be installed.

## Recipe: verified pointing

1. `aos capture screenshot --out=/tmp/s.png` → pick the pixel; global = origin + pixel.
   Or skip the pixels: `aos find --app=X --text=Allow --json`.
2. `aos draw --at=X,Y --text="..." --detach --json` → check `Tip` == X,Y.
3. Optionally screenshot again to see what the human sees.
4. When they have done it: `aos draw stop`.

## Recipe: hide something before a screenshot or recording

A cover is an opaque box over the screen; it shows in `screenshot`, `record`
and the LAN screen-share exactly like on screen.

```
aos draw cover --app=Preview --detach --id=scan              # the whole window, follows it
aos draw cover --app=Mail --rect=0,0,30%,100% --preset=private --detach
aos draw cover --app=Terminal --find=ghp_ --pad=6 --detach --id=token
aos draw cover --rect=100,100,400,200 --color=#1e40af --text="Hidden by request" --detach
aos draw cover update --id=scan --preset=brb                 # swap look in one frame
aos draw cover list                                          # grouped by window
aos draw cover stop --id=scan                                # or `aos draw stop`
```

- Targets: `--rect=x,y,w,h` (global; with `--monitor` relative to it), or a
  window (`--app` / `--title`) — whole, `--rect` inside it in points or `N%`,
  or `--find=<text>` (`--role`, `--nth`, `--pad`, default 4).
- Look: `--color` (name, `#hex`, `#rrggbbaa`; default black), `--text`
  (`\n` for lines; shrinks to fit, never spills), `--text-color`, `--font`,
  `--font-scale`, `--size` (largest), `--weight`, `--align`, `--position`,
  `--margin`, `--border` / `--border-color` / `--radius`. `--preset=` private,
  redacted, brb, or your own under `"presets"` in the draw config.
- A window cover follows the window (move, resize, another monitor), hides
  while it is minimised or hidden, and leaves out windows in front of it.
  `--no-follow` pins it. If the window list cannot be read it stays put.
- Click-through by default; `--block-input` swallows clicks and scrolls.
- `--detach` keeps it up until `cover stop` / `draw stop` (it never lapses on
  its own); without `--detach` it shows for `--duration` (8 s).
- Alpha below 1 is a *tint*: it does not hide anything; never use it to hide.

For a one-off shot, redact inside the file instead (no overlay needed):

```
aos screenshot --app=Terminal --cover-app=Terminal --cover-find=ghp_ --out=/tmp/t.png
aos screenshot --cover="10,10,300,40;400,10,200,40" --cover-preset=private --out=/tmp/s.png
```

The covers are painted into the pixels and read back before the file is
written; live `draw cover` covers are painted in too. Fail closed: text not
found (exit 3), a tint, a missing window or no Screen Recording permission
(exit 1) write no file at all.

## Rules

- Say what to do in the sign, in the human's words ("Click Allow so Terminal
  can control your Mac"), not just "here".
- Never draw over a permission or security prompt to steer the human toward a
  choice they did not ask for; explain the consequence instead.
- Clean up with `aos draw stop` once the step is done.