# aos ocr: text from an image, or from part of the screen

```
aos ocr file receipt.png                 # text in reading order
aos ocr file scan.jpg --json             # items: text + bounds, in the image's own pixels
aos ocr screen --region=100,100,800,400  # part of the screen (same as capture text)
aos ocr screen --monitor=2 --json
aos ocr status                           # which engine, installed?, what to run next
aos ocr install                          # one line: install the engine here
```

## Start with `ocr status`

It prints the engine this machine uses and either `ready:` or `next:` with the
exact command. Do what `next:` says; then the OCR commands work. If an OCR
command fails with "run `aos ocr install`", run it and retry.

| OS | default engine | needs installing? |
|---|---|---|
| macOS | Vision (built in) | no |
| Windows | Windows.Media.Ocr (built in; needs an OCR language: Settings > Time & language) | no |
| Linux | tesseract | yes: `aos ocr install` |

`aos ocr install` picks the package manager (apt, dnf, pacman, yay), uses `sudo`
when you are not root, and installs the packages for English. Without sudo it
prints the commands to run as root and exits 1. `--dry-run` shows the commands
without running them. It is safe to run twice. On macOS and Windows it says
"nothing to install". To use tesseract there too: `brew install tesseract` (or
`aos ocr install tesseract`), then `aos ocr config set engine=tesseract`. If
tesseract is already installed, that one line is all it takes (on Linux it is the
default: nothing to do).

## The config file

`~/.config/aos/ocr.json` (`$XDG_CONFIG_HOME` moves the directory) is layered over
the built-in defaults; a missing file is fine. Show it with `aos ocr config`.

```
aos ocr config set engine=tesseract   # the default engine for THIS OS
aos ocr config set lang=deu           # tesseract language (needs its language data)
aos ocr config set bin=/opt/tesseract/bin/tesseract   # already installed, but off PATH
aos ocr config init                   # write the full config, to edit by hand
aos ocr config path
```

To add an engine or an install recipe, edit the file after `config init`:

```json
{
  "engine": { "linux": "tesseract" },
  "lang": "eng",
  "engines": {
    "tesseract": {
      "bin": "tesseract",
      "args": ["{image}", "stdout", "-l", "{lang}", "--psm", "3", "tsv"],
      "output": "tsv",
      "install": { "apt": ["tesseract-ocr"], "dnf": ["tesseract"], "pacman": ["tesseract", "tesseract-data-eng"] }
    }
  }
}
```

An engine is a command: aos captures the area to a PNG, runs `bin` with `args`
({image} and {lang} filled in) and reads tesseract's TSV from its output, so a
new engine must print that format. `install` maps a package manager name (see
`aos pkg manager`) to packages. An engine named in your file replaces the
built-in one of that name as a whole.

## Reading the result

- Plain output is one line of text per row, in reading order. `--json` gives
  `{rect, source, text, items:[{text, bounds}]}`; for a file, `rect` is the image
  and every box is in its pixels (origin top-left). For the screen, boxes are
  global screen coordinates, so a box centre is where to click.
- OCR is a reading, not the truth: check numbers, codes and names against the
  image before acting on them. Small text, blur, noise and low contrast are where
  engines slip (measured below).
- Exit 0 even when nothing was read (empty output): check the text, not the code.

## How good is it (measured, `test/ocr/`)

Ten generated images run through `ocr file`: clean text, 10 and 13 px UI text,
dark theme, low contrast, blur plus noise, 2-degree tilt, JPEG quality 35, and an
app window with buttons. Mean word recall: Apple Vision 0.99, tesseract 0.84.
Both read clean, dark, JPEG, tilted and low-contrast text perfectly and found all
three buttons in their boxes. Tesseract misses blurred-and-noisy text entirely
and is weaker below about 13 px; Vision misses about 1 word in 11 on the noisy
image. These are synthetic images drawn by Pillow, not real screenshots.

## Where it runs (WSL, SSH)

`ocr screen` follows the person's screen like `capture text`: under WSL it runs in
`aos.exe`. `ocr file`, `ocr status`, `ocr install` and `ocr config` run on the
machine where aos was started, because the file and the engine are there. Under
WSL that means the Linux engine, so `aos ocr install` there installs tesseract
in the WSL distro; `aos ocr file` on a Windows path needs `wslpath`.
