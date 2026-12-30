#!/usr/bin/env python3
"""Draws the icons, the installer's window and the README's banner: app/art/draw.py, with Pillow, on a Mac for tiffutil."""
import io, math, random, struct, subprocess, tempfile
from pathlib import Path
from PIL import Image, ImageDraw, ImageFont

root = Path(__file__).resolve().parents[2]
hx = lambda s: tuple(int(s[i:i + 2], 16) for i in (0, 2, 4))
SKY = [hx(c) for c in ("8fb0e0", "a9c4e8", "c9daef", "eee9dc", "f8ecd6")]
HILLS = [[hx(c) for c in h] for h in (("e3e6cf", "cfd8bb", "b7c7a4"), ("cbd7b0", "b0c596", "96b07e"), ("b9ce98", "97b57a", "7a9c62"), ("a3bf7f", "82a463", "678a4f"))]
CLOUD, SUN, INK = (255, 253, 248), hx("fff6df"), hx("1c1c1a")
COLOURS = {"W": hx("fffdf6"), "S": hx("e4ddcc"), "B": hx("2b2a28"), "E": hx("ffffff")}
SHEEP = """
....WWWWWWW.....
..WWWWWWWWWWW...
.WWWWWWWWWWWBB..
.WWWWWWWWWWBBBB.
WWWWWWWWWWWBEBBB
.WWWWWWWWWWBBBB.
.WSWWSWWWSWWB...
..SSSSSSSSSS....
...BB.....BB....
...BB.....BB....
...BB.....BB....""".strip().split("\n")

bayer = [[0]]
for _ in range(3):
    n = len(bayer)
    bayer = [[4 * bayer[y % n][x % n] + [[0, 2], [3, 1]][y // n][x // n] for x in range(2 * n)] for y in range(2 * n)]
above = lambda x, y: (bayer[y % 8][x % 8] + .5) / 64


def ramp(colours, t, x, y):
    t = max(0, min(.9999, t)) * (len(colours) - 1)
    return colours[int(t) + (t - int(t) > above(x, y))]


def meadow(w, h, horizon, step, sun, clouds, seed, f=1.0):
    """A dithered sky over four hills, one pixel for each cell."""
    random.seed(seed)
    phase = [random.random() * 6.28 for _ in range(12)]
    im = Image.new("RGB", (w, h))
    hill = lambda k, x: h * (horizon + k * step + .3 * step * math.sin(x / w * f * 6.28 * (.8 + .35 * k) + phase[k]) + .14 * step * math.sin(x / w * f * 6.28 * (2.1 + .5 * k) + phase[k + 4]))
    for x in range(w):
        for y in range(h):
            c = ramp(SKY, y / (h * (horizon + .1)), x, y)
            if sun:
                r, d = sun[2] * h, math.hypot(x - sun[0] * w, y - sun[1] * h)
                if d < r: c = SUN
                elif d < 3 * r and (1 - (d - r) / (2 * r)) * .55 > above(x, y): c = SKY[-1]
            for cx, cy, cw, ch in clouds:
                q = ((x - cx * w) / (cw * w)) ** 2 + ((y - cy * h) / (ch * h)) ** 2
                if q < 1 and (1 - q) * 1.5 > above(x, y): c = CLOUD
            for k in range(4):
                if y >= hill(k, x):
                    c = ramp(HILLS[k], (y - hill(k, x)) / (h * 1.7 * step) + (hill(k, x + 3) - hill(k, x - 3)) / 6 * 1.1 + .06, x, y)
            im.putpixel((x, y), c)
    return im


def sheep(im, x, y, cell, left=False):
    draw = ImageDraw.Draw(im)
    for j, row in enumerate(SHEEP):
        for i, c in enumerate(row[::-1] if left else row):
            if c != ".":
                draw.rectangle((x + i * cell, y + j * cell, x + (i + 1) * cell - 1, y + (j + 1) * cell - 1), COLOURS[c])


def icon(cell, scenery, inset=100):
    """1024 pixels, with the shape and the margin that a Mac's icons have."""
    size = 1024 - 2 * inset
    if scenery:
        art = meadow(103, 103, .62, .1, None, [(.24, .17, .15, .045), (.33, .13, .08, .05), (.82, .29, .12, .03)], 5, .5).resize((1030, 1030), 0).crop((0, 0, 1024, 1024))
    else:
        art = Image.new("RGB", (1024, 1024), SKY[1])
        ImageDraw.Draw(art).rectangle((0, 690, 1024, 1024), HILLS[2][1])
    x, y = 512 - 8 * cell, 500 - 5 * cell
    sheep(art, x, y, cell)
    big = Image.new("L", (2048, 2048))
    n, half = 5, size  # a superellipse, at twice the size
    ring = [(1024 + math.copysign(abs(math.cos(t)) ** (2 / n), math.cos(t)) * half, 1024 + math.copysign(abs(math.sin(t)) ** (2 / n), math.sin(t)) * half) for t in (i / 720 * 2 * math.pi for i in range(720))]
    ImageDraw.Draw(big).polygon(ring, 255)
    out = Image.new("RGBA", (1024, 1024))
    out.paste(art, (0, 0), big.resize((1024, 1024), Image.LANCZOS))
    return out


def inter(size, weight=600):
    font = ImageFont.truetype(str(root / "app/kit/inter.woff2"), size)
    try: font.set_variation_by_axes([weight] if len(font.get_variation_axes()) == 1 else [min(32, size), weight])
    except OSError: pass
    return font


def disk(scale):
    """The window of the installer, 720 by 460. app/art/DS_Store puts the icons at 180 and 540 from the left, 236 from the top."""
    im = meadow(180, 115, .73, .075, (.88, .14, .05), [(.12, .14, .07, .035), (.17, .1, .04, .04), (.7, .26, .06, .025)], 5, .8).resize((720 * scale, 460 * scale), 0)
    draw = ImageDraw.Draw(im)
    draw.text((360 * scale, 66 * scale), "Drag herdctrl into Applications", INK, inter(30 * scale), anchor="mm")
    for x, y in [(i, 0) for i in range(-7, 7)] + [(5, -1), (5, 1), (4, -2), (4, 2), (3, -3), (3, 3)]:
        draw.rectangle(((360 + x * 6) * scale, (228 + y * 6) * scale, (366 + x * 6) * scale - 1, (234 + y * 6) * scale - 1), INK)
    for x, y, cell, left in ((64, 384, 4, False), (318, 372, 3, True), (560, 388, 5, True)):
        sheep(im, x * scale, y * scale, cell * scale, left)
    return im


def banner():
    im = meadow(440, 185, .5, .14, (.85, .24, .07), [(.15, .2, .06, .04), (.19, .16, .035, .045), (.73, .44, .04, .018)], 3).resize((1760, 740), 0)
    ImageDraw.Draw(im).text((880, 236), "herdctrl", INK, inter(150), anchor="mm")
    for x, y, cell, left in ((250, 500, 12, False), (790, 430, 8, True), (1290, 520, 14, True)):
        sheep(im, x, y, cell, left)
    return im


def ico(images):
    """Each size drawn on its own, because Pillow would make the small ones from the large one."""
    parts = []
    for im in images:
        file = io.BytesIO()
        im.save(file, "PNG", optimize=True)
        parts.append(file.getvalue())
    head, at = struct.pack("<3H", 0, 1, len(parts)), 6 + 16 * len(parts)
    for im, data in zip(images, parts):
        head += struct.pack("<4B2H2I", im.width % 256, im.height % 256, 0, 0, 1, 32, len(data), at)
        at += len(data)
    return head + b"".join(parts)


if __name__ == "__main__":
    large, small = icon(40, True), icon(46, False)
    large.save(root / "app/art/icon.png", optimize=True)
    small.save(root / "app/art/icon-small.png", optimize=True)
    # Elsewhere an icon has no margin.
    wide, tight = icon(46, True, 24), icon(56, False, 16)
    wide.resize((256, 256), Image.LANCZOS).save(root / "packaging/linux/herdctrl.png", optimize=True)
    (root / "packaging/windows/herdctrl.ico").write_bytes(ico([(tight if n <= 64 else wide).resize((n, n), Image.LANCZOS) for n in (16, 32, 48, 64, 128, 256)]))
    banner().quantize(64).save(root / "docs/art/banner.png", optimize=True)
    with tempfile.TemporaryDirectory() as made:
        files = [f"{made}/{scale}.png" for scale in (1, 2)]
        for scale, file in enumerate(files, 1): disk(scale).save(file, dpi=(72 * scale, 72 * scale))
        subprocess.run(["tiffutil", "-cathidpicheck", *files, "-out", root / "app/art/disk.tiff"], check=True, stdout=subprocess.DEVNULL)
