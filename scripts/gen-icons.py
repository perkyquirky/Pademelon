#!/usr/bin/env python3
"""gen-icons.py writes the Pademelon icons for dashboards to images/icons/.

The script reads the mascot map (PDM_MAP) and the colours of the tab icon
(FAVICON_PAL) from internal/web/index.html. Thus the icons and the mascot
in the web UI cannot become different.

It writes two variants, each as SVG and as PNG:
  pademelon       the colours of the tab icon
  pademelon_dark  black and white only

The background is transparent. The script needs only Python 3.

Usage:
  scripts/gen-icons.py
"""

import pathlib
import re
import struct
import zlib

ROOT = pathlib.Path(__file__).resolve().parent.parent
PAGE = ROOT / "internal" / "web" / "index.html"
OUT = ROOT / "images" / "icons"
PNG_SIZE = 512

# The black and white variant. The outline, the eyes and the nose are
# black. The body, the inner ears and the muzzle are white.
DARK_PAL = {
    "o": "#000000",
    "b": "#ffffff",
    "e": "#ffffff",
    "l": "#ffffff",
    "y": "#000000",
    "n": "#000000",
}


def read_map(html):
    block = re.search(r"const PDM_MAP = \[(.*?)\];", html, re.S).group(1)
    rows = re.findall(r'"([^"]+)"', block)
    if not rows or any(len(r) != len(rows[0]) for r in rows):
        raise SystemExit("PDM_MAP in index.html has rows of different length")
    return rows


def read_pal(html):
    block = re.search(r"const FAVICON_PAL = \{(.*?)\};", html, re.S).group(1)
    return dict(re.findall(r'(\w):\s*"(#[0-9a-fA-F]{6})"', block))


def svg(rows, pal):
    w, h = len(rows[0]), len(rows)
    rects = []
    for y, row in enumerate(rows):
        x = 0
        while x < w:
            c = row[x]
            if c not in pal:
                x += 1
                continue
            # Join a run of the same colour into one rect. This gives no
            # seams between pixels and a smaller file.
            end = x
            while end < w and row[end] == c:
                end += 1
            rects.append(
                f'<rect x="{x}" y="{y}" width="{end - x}" height="1" fill="{pal[c]}"/>'
            )
            x = end
    body = "\n  ".join(rects)
    return (
        f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {w} {h}" '
        f'width="{PNG_SIZE}" height="{PNG_SIZE * h // w}" shape-rendering="crispEdges">\n'
        f"  <title>Pademelon</title>\n  {body}\n</svg>\n"
    )


def png(rows, pal, size):
    w, h = len(rows[0]), len(rows)
    scale = size // max(w, h)
    pw, ph = w * scale, h * scale

    def rgba(c):
        if c not in pal:
            return b"\x00\x00\x00\x00"
        v = pal[c].lstrip("#")
        return bytes.fromhex(v) + b"\xff"

    raw = bytearray()
    for row in rows:
        line = b"".join(rgba(c) * scale for c in row)
        for _ in range(scale):
            raw += b"\x00" + line

    def chunk(kind, data):
        crc = zlib.crc32(kind + data) & 0xFFFFFFFF
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", crc)

    ihdr = struct.pack(">IIBBBBB", pw, ph, 8, 6, 0, 0, 0)
    return (
        b"\x89PNG\r\n\x1a\n"
        + chunk(b"IHDR", ihdr)
        + chunk(b"IDAT", zlib.compress(bytes(raw), 9))
        + chunk(b"IEND", b"")
    )


def main():
    html = PAGE.read_text(encoding="utf-8")
    rows = read_map(html)
    variants = {"pademelon": read_pal(html), "pademelon_dark": DARK_PAL}
    OUT.mkdir(parents=True, exist_ok=True)
    for name, pal in variants.items():
        missing = {c for r in rows for c in r if c != "."} - pal.keys()
        if missing:
            raise SystemExit(f"{name}: no colour for {sorted(missing)}")
        (OUT / f"{name}.svg").write_text(svg(rows, pal), encoding="utf-8")
        (OUT / f"{name}.png").write_bytes(png(rows, pal, PNG_SIZE))
        print(f"wrote images/icons/{name}.svg and {name}.png")


if __name__ == "__main__":
    main()
