# aos ocr: the engine, its config, and installing it

```
aos ocr shot.png              # text of an image (PNG, JPEG, GIF; - for stdin)
aos ocr shot.png --json       # lines with boxes, in image pixels
aos ocr status                # engine, installed?, the next command
aos ocr install               # one line: install the engine here
```

Start with `ocr status`. It ends with `ready:` or `next:` and the exact command.
If `aos ocr` fails with "run `aos ocr install`", run it and retry.

| OS | engine | install |
|---|---|---|
| macOS | Apple Vision (built in) | none |
| Windows | Windows.Media.Ocr (built in) | none |
| Linux | tesseract | `aos ocr install` |
| Linux in WSL | Windows OCR through `aos.exe`; tesseract if that is unavailable | as above |

`ocr install` uses apt, dnf, pacman or yay and adds `sudo` when you are not root.
Without sudo it prints the commands to run as root (exit 1). `--dry-run` prints them only. Already
installed: it says so and does nothing.

## Config: `~/.config/aos/ocr.json`

```
aos ocr config                         # path and effective settings
aos ocr config set engine=tesseract    # default engine for THIS OS (e.g. on macOS)
aos ocr config set lang=deu            # tesseract language
aos ocr config set bin=/opt/tesseract/bin/tesseract   # installed, but off PATH
aos ocr config init                    # write the full file, to add engines / install recipes
```

An engine is a command that prints tesseract TSV (`bin`, `args` with {image} and
{lang}, `install`: package manager name -> packages). Your file overrides the
built-in defaults; a missing file is fine.

## Notes

- OCR is a reading: check numbers, codes and names against the image.
- Screen text (`capture text`, `window text --source=ocr`, `find`) uses the same
  engine config on every OS.
- `ocr install`, `status` and `config` run on the machine where aos started.
  Image OCR in WSL goes to Windows when it can; `ocr install` there installs the
  Linux fallback.
- Measured (generated test images, `test/ocr/`): Vision mean word recall 0.99,
  tesseract 0.84. Tesseract misses blur plus noise and text under about 13 px.
