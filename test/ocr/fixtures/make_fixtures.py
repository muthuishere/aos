#!/usr/bin/env python3
"""Generate the OCR test images and the text each one must read back.

Run by the `fixtures` service of docker-compose.yml (python + Pillow), and
checked in so the suite also runs without it. Everything is drawn with
Pillow's bundled font, so the images are the same on every machine.

Each case writes <name>.png (or .jpg) and <name>.txt, the expected lines.
buttons.json holds the boxes the UI case must be found at.
"""
import json
import random
import sys
from pathlib import Path

from PIL import Image, ImageDraw, ImageFilter, ImageFont

OUT = Path(sys.argv[1] if len(sys.argv) > 1 else ".")
random.seed(7)


def font(size):
    return ImageFont.load_default(size=size)


def text_image(lines, size, fg, bg, pad=24, gap=1.5, width=None):
    f = font(size)
    probe = ImageDraw.Draw(Image.new("RGB", (10, 10)))
    w = max(int(probe.textlength(line, font=f)) for line in lines) + pad * 2
    h = int(size * gap) * len(lines) + pad * 2
    img = Image.new("RGB", (width or w, h), bg)
    d = ImageDraw.Draw(img)
    y = pad
    for line in lines:
        d.text((pad, y), line, font=f, fill=fg)
        y += int(size * gap)
    return img


def save(name, img, lines, ext="png", **kw):
    img.save(OUT / f"{name}.{ext}", **kw)
    (OUT / f"{name}.txt").write_text("\n".join(lines) + "\n")


PARA = [
    "The quick brown fox jumps over the lazy dog.",
    "Pack my box with five dozen liquor jugs.",
    "How vexingly quick daft zebras jump!",
]
UI = ["File  Edit  View  Window  Help", "Settings", "Wi-Fi connected to Office-5G", "Battery 82% - 3 hours remaining"]
INVOICE = ["Invoice #4821", "Total: $1,284.50", "Due 2026-12-31", "Ref AB-7731/09"]

# clean: the floor. If this fails the engine is not working at all.
save("clean_paragraph", text_image(PARA, 28, "black", "white"), PARA)
save("clean_numbers", text_image(INVOICE, 26, "black", "white"), INVOICE)

# UI-sized text, what a screenshot of an app looks like.
save("ui_small", text_image(UI, 13, "#202020", "#f2f2f2", pad=16, gap=1.8), UI)
save("ui_tiny", text_image(UI, 10, "#202020", "#f2f2f2", pad=16, gap=1.9), UI)

# dark theme and low contrast.
save("dark_theme", text_image(PARA, 22, "#d4d4d4", "#1e1e1e"), PARA)
save("low_contrast", text_image(PARA, 24, "#8a8a8a", "#c8c8c8"), PARA)

# photo-like damage: blur and noise, a small tilt, heavy JPEG.
img = text_image(PARA, 26, "black", "white").filter(ImageFilter.GaussianBlur(1.1))
px = img.load()
for _ in range(img.width * img.height // 12):
    x, y = random.randrange(img.width), random.randrange(img.height)
    v = random.randint(0, 255)
    px[x, y] = (v, v, v)
save("blurred_noisy", img, PARA)
tilt = text_image(PARA, 28, "black", "white").rotate(2, expand=True, fillcolor="white", resample=Image.BICUBIC)
save("tilted_2deg", tilt, PARA)
save("jpeg_q35", text_image(PARA, 28, "black", "white"), PARA, ext="jpg", quality=35)

# a small app window with buttons, to check word boxes (what `find` clicks).
W, H = 520, 180
win = Image.new("RGB", (W, H), "#ececec")
d = ImageDraw.Draw(win)
d.text((24, 20), "Allow location access?", font=font(22), fill="#111111")
buttons = {}
for label, x in (("Cancel", 40), ("Allow", 220), ("Save", 380)):
    box = (x, 100, x + 110, 140)
    d.rectangle(box, fill="#ffffff", outline="#555555", width=2)
    tw = d.textlength(label, font=font(20))
    d.text((x + (110 - tw) / 2, 108), label, font=font(20), fill="#111111")
    buttons[label] = [box[0], box[1], box[2] - box[0], box[3] - box[1]]
save("buttons", win, ["Allow location access?", "Cancel Allow Save"])
(OUT / "buttons.json").write_text(json.dumps(buttons, indent=2) + "\n")
print("wrote fixtures to", OUT)
