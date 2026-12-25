#!/usr/bin/env python3
"""build.py makes the website of Pademelon in an output folder.

The website has two pages:
  /       site/index.html, copied with no changes
  /demo/  internal/web/index.html, the real page of Pademelon, with
          site/demo/demo.js in place of the server

The build takes the demo from the real page at each run. Thus the demo and
the product cannot become different. The script needs only Python 3.

Usage:
  python3 site/build.py <output folder>
"""

import json
import pathlib
import re
import shutil
import sys

SITE = pathlib.Path(__file__).resolve().parent
ROOT = SITE.parent
WEB = ROOT / "internal" / "web"
ICONS = ROOT / "images" / "icons"

PLACEHOLDER = '<script id="pd-i18n" type="application/json">{}</script>'
I18N_TAG = '<script src="/i18n.js"></script>'
TITLE_END = "</title>"


def replace_once(text, old, new):
    """Replace old, and stop the build if the page changed its form."""
    if text.count(old) != 1:
        sys.exit(f"build.py: expected one {old!r} in internal/web/index.html, found {text.count(old)}")
    return text.replace(old, new)


def languages():
    """Read the language list from i18n.go, the same list as the server."""
    src = (WEB / "i18n.go").read_text(encoding="utf-8")
    found = re.findall(r'\{Code: "([^"]+)", Name: "([^"]+)"', src)
    if len(found) < 2:
        sys.exit("build.py: no language list in internal/web/i18n.go")
    return [{"code": code, "name": name} for code, name in found]


def catalog(code):
    """Read one catalog. The keys that start with _ are notes for translators."""
    data = json.loads((WEB / "i18n" / f"{code}.json").read_text(encoding="utf-8"))
    return {k: v for k, v in data.items() if not k.startswith("_")}


def script_json(data):
    """Write JSON that is safe in a script element."""
    return json.dumps(data, ensure_ascii=False).replace("<", "\\u003c")


def build_demo(out):
    langs = languages()
    (out / "i18n").mkdir(parents=True)
    for lang in langs:
        if lang["code"] != "en":
            (out / "i18n" / f'{lang["code"]}.json').write_text(
                json.dumps(catalog(lang["code"]), ensure_ascii=False), encoding="utf-8")

    block = {"lang": "en", "dir": "ltr", "en": catalog("en"), "cat": {}, "languages": langs}
    page = (WEB / "index.html").read_text(encoding="utf-8")
    page = replace_once(page, PLACEHOLDER,
                        f'<script id="pd-i18n" type="application/json">{script_json(block)}</script>')
    # demo.js must run before i18n.js: it sets the language and the sample API.
    page = replace_once(page, I18N_TAG, '<script src="demo.js"></script>\n<script src="i18n.js"></script>')
    # A search result must open the website, not the demo.
    page = replace_once(page, TITLE_END, TITLE_END + '\n<meta name="robots" content="noindex">')
    (out / "index.html").write_text(page, encoding="utf-8")
    shutil.copy(WEB / "i18n.js", out / "i18n.js")
    shutil.copy(SITE / "demo" / "demo.js", out / "demo.js")


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    out = pathlib.Path(sys.argv[1]).resolve()
    if out.exists() and any(out.iterdir()):
        sys.exit(f"build.py: {out} is not empty")
    out.mkdir(parents=True, exist_ok=True)
    for name in ("index.html", "style.css"):
        shutil.copy(SITE / name, out / name)
    for name in ("img", "fonts"):
        shutil.copytree(SITE / name, out / name)
    for name in ("pademelon.svg", "pademelon.png"):
        shutil.copy(ICONS / name, out / "img" / name)
    build_demo(out / "demo")
    print(f"built {out}")


if __name__ == "__main__":
    main()
