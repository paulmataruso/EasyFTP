#!/usr/bin/env python3
"""WCAG 2.2 contrast check for design/prototype/assets/tokens.css.

Resolves the token cascade for light and dark themes, for the default brand and for every
[data-brand] preset, then checks the text (4.5:1) and non-text (3:1) pairs the UI relies on.
Exit status 1 if any required pair fails. Usage: python3 design/tools/check_contrast.py
"""
import re
import sys
from pathlib import Path

CSS = Path(__file__).resolve().parents[1] / "prototype" / "assets" / "tokens.css"

# (foreground, background, minimum, label). Text pairs need 4.5, UI component/graphics pairs 3.0.
PAIRS = [
    ("--text", "--bg-canvas", 4.5, "body text on canvas"),
    ("--text", "--bg-sidebar", 4.5, "body text on sidebar"),
    ("--text", "--bg-elevated", 4.5, "body text on menus/dialogs"),
    ("--text", "--accent-subtle", 4.5, "file name on selected row"),
    ("--text-secondary", "--bg-canvas", 4.5, "secondary text on canvas"),
    ("--text-secondary", "--bg-sidebar", 4.5, "nav item on sidebar"),
    ("--text-secondary", "--bg-subtle", 4.5, "secondary text on subtle"),
    ("--text-secondary", "--bg-elevated", 4.5, "secondary text on menus"),
    ("--text-tertiary", "--bg-canvas", 4.5, "meta text on canvas"),
    ("--text-tertiary", "--bg-sidebar", 4.5, "meta text on sidebar"),
    ("--text-tertiary", "--bg-subtle", 4.5, "meta text on subtle"),
    ("--text-tertiary", "--bg-elevated", 4.5, "meta text on menus/panel"),
    ("--text-tertiary", "--accent-subtle", 4.5, "meta text on selected row"),
    ("--accent-fg", "--bg-canvas", 4.5, "link / brand text on canvas"),
    ("--accent-fg", "--bg-sidebar", 4.5, "brand text on sidebar"),
    ("--accent-fg", "--accent-subtle", 4.5, "active nav item text"),
    ("--accent-on", "--accent-bg", 4.5, "primary button label"),
    ("--accent-on", "--accent-bg-hover", 4.5, "primary button label (hover)"),
    ("--focus-ring", "--bg-canvas", 3.0, "focus ring on canvas"),
    ("--focus-ring", "--bg-sidebar", 3.0, "focus ring on sidebar"),
    ("--accent-fg", "--bg-canvas", 3.0, "progress fill, checkbox border, active markers"),
    ("--border-input", "--bg-canvas", 3.0, "input and checkbox border"),
    ("--border-input", "--bg-elevated", 3.0, "input border in dialogs"),
    ("--icon", "--bg-canvas", 3.0, "action icons"),
    ("--icon-folder", "--bg-canvas", 3.0, "folder icon stroke"),
    ("--success-fg", "--bg-canvas", 4.5, "success text"),
    ("--success-fg", "--success-bg", 4.5, "success badge"),
    ("--warning-fg", "--bg-canvas", 4.5, "warning text"),
    ("--warning-fg", "--warning-bg", 4.5, "warning badge / banner"),
    ("--danger-fg", "--bg-canvas", 4.5, "error text"),
    ("--danger-fg", "--danger-bg", 4.5, "danger badge / banner"),
    ("--info-fg", "--info-bg", 4.5, "info banner"),
    ("--text-inverse", "--bg-inverse", 4.5, "toast"),
    ("--warning-solid", "--bg-canvas", 3.0, "paused progress bar"),
    ("--danger-solid", "--bg-canvas", 3.0, "failed progress bar"),
    ("--success-solid", "--bg-canvas", 3.0, "complete indicator"),
]
ADVISORY = [(f"--ft-{k}", "--bg-canvas", 3.0, f"file-type icon {k}")
            for k in ("pdf", "image", "sheet", "doc", "slides", "archive", "cad", "video")] + [
    ("--accent-bg", "--bg-canvas", 3.0, "primary button fill boundary (label carries identity)")]
WHITE_ON = [("#ffffff", "--danger-solid", 4.5, "danger button label")]


def blocks(css):
    css = re.sub(r"/\*.*?\*/", "", css, flags=re.S)
    for m in re.finditer(r"([^{}]+)\{([^{}]*)\}", css):
        sel = " ".join(m.group(1).split())
        decls = dict(re.findall(r"(--[\w-]+)\s*:\s*([^;]+);", m.group(2)))
        yield sel, decls


def build_env(css, theme, brand):
    env = {}
    for sel, decls in blocks(css):
        if sel.startswith("@font-face"):
            continue
        if sel == ":root" or sel.startswith(":root,"):
            env.update(decls)
    for sel, decls in blocks(css):
        if brand and sel == f'[data-brand="{brand}"]':
            env.update(decls)
    if theme == "dark":
        for sel, decls in blocks(css):
            if sel == '[data-theme="dark"]':
                env.update(decls)
    return env


def resolve(env, value, depth=0):
    value = value.strip()
    m = re.fullmatch(r"var\((--[\w-]+)\)", value)
    if m:
        if depth > 20:
            raise ValueError(value)
        return resolve(env, env[m.group(1)], depth + 1)
    return value


def lum(hexcol):
    h = hexcol.lstrip("#")
    if len(h) == 3:
        h = "".join(c * 2 for c in h)
    rgb = [int(h[i:i + 2], 16) / 255 for i in (0, 2, 4)]
    lin = [c / 12.92 if c <= 0.04045 else ((c + 0.055) / 1.055) ** 2.4 for c in rgb]
    return 0.2126 * lin[0] + 0.7152 * lin[1] + 0.0722 * lin[2]


def ratio(a, b):
    la, lb = sorted((lum(a), lum(b)), reverse=True)
    return (la + 0.05) / (lb + 0.05)


def main():
    css = CSS.read_text()
    brands = [None] + re.findall(r'\[data-brand="([\w-]+)"\]', css)
    failures = 0
    for brand in brands:
        for theme in ("light", "dark"):
            env = build_env(css, theme, brand)
            name = f"{brand or 'default'}/{theme}"
            rows = []
            for fg, bg, need, label in PAIRS + WHITE_ON + ADVISORY:
                f = fg if fg.startswith("#") else resolve(env, env[fg])
                b = resolve(env, env[bg])
                if not (f.startswith("#") and b.startswith("#")):
                    continue
                r = ratio(f, b)
                advisory = (fg, bg, need, label) in ADVISORY
                ok = r >= need
                if not ok and not advisory:
                    failures += 1
                if not ok:
                    rows.append(f"  {'WARN' if advisory else 'FAIL'} {r:5.2f} < {need}  {label}  ({fg} {f} on {bg} {b})")
            print(f"{name}: {'ok' if not rows else ''}")
            print("\n".join(rows)) if rows else None
    print(f"\n{failures} required pair(s) failing")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
