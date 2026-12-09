#!/usr/bin/env python3
"""gen-console-layouts.py writes the keyboard layout tables of the console
paste into internal/web/console.html.

The paste sends physical keys, and the guest keymap turns them into
characters. The tables must thus match the keymaps of the guests. Linux
guests get their keymaps from xkeyboard-config, and the text console
keymaps (kbd) follow it. This script compiles each layout with
libxkbcommon and reads the character of each key at each level. Thus no
table comes from memory.

The script is not a CI step. The container has no libxkbcommon. Run the
script by hand, and review the diff, as for scripts/update-novnc.sh.

Usage:
  scripts/gen-console-layouts.py          write the tables
  scripts/gen-console-layouts.py --check  exit 1 if the tables are old

Needs: Python 3, libxkbcommon.so.0 and xkeyboard-config.
"""

import ctypes
import ctypes.util
import json
import pathlib
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
PAGE = ROOT / "internal" / "web" / "console.html"
BEGIN = "// BEGIN GENERATED LAYOUTS (scripts/gen-console-layouts.py)\n"
END = "// END GENERATED LAYOUTS\n"

# KEYS gives each key of the table: the browser code, which noVNC turns
# into a scancode, and the Linux evdev key number. The two ISO keys come
# last. The page uses them only for a character that no other key gives.
KEYS = [
    ("Backquote", 41), ("Digit1", 2), ("Digit2", 3), ("Digit3", 4),
    ("Digit4", 5), ("Digit5", 6), ("Digit6", 7), ("Digit7", 8),
    ("Digit8", 9), ("Digit9", 10), ("Digit0", 11), ("Minus", 12),
    ("Equal", 13),
    ("KeyQ", 16), ("KeyW", 17), ("KeyE", 18), ("KeyR", 19), ("KeyT", 20),
    ("KeyY", 21), ("KeyU", 22), ("KeyI", 23), ("KeyO", 24), ("KeyP", 25),
    ("BracketLeft", 26), ("BracketRight", 27), ("Backslash", 43),
    ("KeyA", 30), ("KeyS", 31), ("KeyD", 32), ("KeyF", 33), ("KeyG", 34),
    ("KeyH", 35), ("KeyJ", 36), ("KeyK", 37), ("KeyL", 38),
    ("Semicolon", 39), ("Quote", 40),
    ("KeyZ", 44), ("KeyX", 45), ("KeyC", 46), ("KeyV", 47), ("KeyB", 48),
    ("KeyN", 49), ("KeyM", 50), ("Comma", 51), ("Period", 52),
    ("Slash", 53),
    ("IntlBackslash", 86), ("IntlRo", 89),
]

# LAYOUTS gives each layout: the id in the page, the label, and the
# xkeyboard-config layout and variant. The label names the country and
# the letter order.
LAYOUTS = [
    ("us", "English US (QWERTY)", "us", ""),
    ("us-intl", "English US International, Dutch (QWERTY)", "us", "intl"),
    ("gb", "English UK (QWERTY)", "gb", ""),
    ("ie", "Irish (QWERTY)", "ie", ""),
    ("ca-fr", "Canadian French (QWERTY)", "ca", ""),
    ("fr", "French (AZERTY)", "fr", ""),
    ("be", "Belgian (AZERTY)", "be", ""),
    ("de", "German and Austrian (QWERTZ)", "de", ""),
    ("ch-de", "Swiss German (QWERTZ)", "ch", ""),
    ("ch-fr", "Swiss French (QWERTZ)", "ch", "fr"),
    ("cz", "Czech (QWERTZ)", "cz", ""),
    ("sk", "Slovak (QWERTZ)", "sk", ""),
    ("hu", "Hungarian (QWERTZ)", "hu", ""),
    ("pl", "Polish programmer's (QWERTY)", "pl", ""),
    ("es", "Spanish (QWERTY)", "es", ""),
    ("latam", "Latin American (QWERTY)", "latam", ""),
    ("pt", "Portuguese (QWERTY)", "pt", ""),
    ("br", "Brazilian ABNT2 (QWERTY)", "br", ""),
    ("it", "Italian (QWERTY)", "it", ""),
    ("se", "Swedish (QWERTY)", "se", ""),
    ("fi", "Finnish (QWERTY)", "fi", ""),
    ("no", "Norwegian (QWERTY)", "no", ""),
    ("dk", "Danish (QWERTY)", "dk", ""),
]

# DEAD_SPACE gives the character that a dead key and then Space make.
# The X compose table and the Linux console agree only for these five.
# The page does not use the other dead keys.
DEAD_SPACE = {
    "dead_grave": "`",
    "dead_acute": "'",
    "dead_circumflex": "^",
    "dead_tilde": "~",
    "dead_diaeresis": '"',
}

# LEVELS gives the modifiers of each level: none, Shift, AltGr, and Shift
# with AltGr. AltGr is the LevelThree modifier, which the pc keymaps put
# on Mod5.
LEVELS = [(), ("Shift",), ("Mod5",), ("Shift", "Mod5")]


class RuleNames(ctypes.Structure):
    _fields_ = [(n, ctypes.c_char_p) for n in ("rules", "model", "layout", "variant", "options")]


def load_xkb():
    """Load libxkbcommon and set the types of the functions that the script uses."""
    lib = ctypes.CDLL(ctypes.util.find_library("xkbcommon") or "libxkbcommon.so.0")
    vp, u32 = ctypes.c_void_p, ctypes.c_uint32
    lib.xkb_context_new.restype = vp
    lib.xkb_context_new.argtypes = [ctypes.c_int]
    lib.xkb_keymap_new_from_names.restype = vp
    lib.xkb_keymap_new_from_names.argtypes = [vp, ctypes.POINTER(RuleNames), ctypes.c_int]
    lib.xkb_keymap_unref.argtypes = [vp]
    lib.xkb_keymap_mod_get_index.restype = u32
    lib.xkb_keymap_mod_get_index.argtypes = [vp, ctypes.c_char_p]
    lib.xkb_state_new.restype = vp
    lib.xkb_state_new.argtypes = [vp]
    lib.xkb_state_unref.argtypes = [vp]
    lib.xkb_state_update_mask.argtypes = [vp, u32, u32, u32, u32, u32, u32]
    lib.xkb_state_key_get_one_sym.restype = u32
    lib.xkb_state_key_get_one_sym.argtypes = [vp, u32]
    lib.xkb_keysym_to_utf32.restype = u32
    lib.xkb_keysym_to_utf32.argtypes = [u32]
    lib.xkb_keysym_get_name.restype = ctypes.c_int
    lib.xkb_keysym_get_name.argtypes = [u32, ctypes.c_char_p, ctypes.c_size_t]
    return lib


def keysym_name(lib, sym):
    """Return the xkb name of a keysym, for example dead_acute."""
    buf = ctypes.create_string_buffer(64)
    lib.xkb_keysym_get_name(sym, buf, len(buf))
    return buf.value.decode()


def printable(ch):
    """Return True if the page can type the character as text."""
    cp = ord(ch)
    return cp >= 0x20 and cp != 0x7F and not 0x80 <= cp < 0xA0 and ch != " "


def read_layout(lib, ctx, layout, variant):
    """Compile one layout and return its levels and its dead key levels.

    Each level is a string with one character for each key in KEYS. A
    space means that the key gives no character at that level.
    """
    names = RuleNames(b"evdev", b"pc105", layout.encode(), variant.encode(), None)
    keymap = lib.xkb_keymap_new_from_names(ctx, ctypes.byref(names), 0)
    if not keymap:
        sys.exit(f"libxkbcommon cannot compile the layout {layout}({variant})")
    state = lib.xkb_state_new(keymap)
    levels, dead_levels = [], []
    for mods in LEVELS:
        mask = 0
        for mod in mods:
            mask |= 1 << lib.xkb_keymap_mod_get_index(keymap, mod.encode())
        lib.xkb_state_update_mask(state, mask, 0, 0, 0, 0, 0)
        row, dead_row = [], []
        for _, evdev in KEYS:
            sym = lib.xkb_state_key_get_one_sym(state, evdev + 8)
            cp = lib.xkb_keysym_to_utf32(sym)
            ch = chr(cp) if cp else ""
            row.append(ch if ch and printable(ch) else " ")
            dead_row.append(DEAD_SPACE.get(keysym_name(lib, sym), " ") if not cp else " ")
        levels.append("".join(row))
        dead_levels.append("".join(dead_row))
    lib.xkb_state_unref(state)
    lib.xkb_keymap_unref(keymap)
    return levels, dead_levels


def generate():
    """Return the generated JavaScript block."""
    lib = load_xkb()
    ctx = lib.xkb_context_new(0)
    if not ctx:
        sys.exit("libxkbcommon cannot make a context")
    out = [BEGIN]
    out.append("// Do not edit this block. Run the script to change it.\n")
    out.append("const KEY_CODES = " + json.dumps([code for code, _ in KEYS]) + ";\n")
    out.append("const LAYOUTS = {\n")
    for key, label, layout, variant in LAYOUTS:
        levels, dead_levels = read_layout(lib, ctx, layout, variant)
        source = layout + (f"({variant})" if variant else "")
        out.append(f"  {json.dumps(key)}: {{ label: {json.dumps(label)}, xkb: {json.dumps(source)},\n")
        out.append("    levels: [\n")
        out.extend(f"      {json.dumps(r, ensure_ascii=False)},\n" for r in levels)
        out.append("    ],\n")
        out.append("    dead: [\n")
        out.extend(f"      {json.dumps(r, ensure_ascii=False)},\n" for r in dead_levels)
        out.append("    ] },\n")
    out.append("};\n")
    out.append(END)
    return "".join(out)


def main():
    page = PAGE.read_text(encoding="utf-8")
    start, end = page.find(BEGIN), page.find(END)
    if start < 0 or end < start:
        sys.exit(f"{PAGE} has no generated block")
    new = page[:start] + generate() + page[end + len(END):]
    if "--check" in sys.argv[1:]:
        if new != page:
            sys.exit("the layout tables are old: run scripts/gen-console-layouts.py")
        print("the layout tables are current")
        return
    PAGE.write_text(new, encoding="utf-8")
    print(f"wrote {len(LAYOUTS)} layouts to {PAGE.relative_to(ROOT)}")


if __name__ == "__main__":
    main()
