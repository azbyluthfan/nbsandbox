# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""Run once at image build (runner-image/Dockerfile): makes matplotlib fall
back across the image's Noto fonts, then builds its font list.

matplotlib draws each character with the first font of rcParams
["font.family"] that has it. Its default, "sans-serif" (DejaVu Sans), has no
Arabic letters, Indic or Thai scripts, or Chinese, Japanese and Korean
characters; they came out as boxes. The family becomes "sans-serif" (still
DejaVu Sans first, so charts look as before) followed by Noto families.

The change is to matplotlib's own matplotlibrc, the file its defaults come
from, so rcdefaults() and plt.style.use("default") keep it.

The font list is written to the directory given as the only argument; the
runner copies it into $MPLCONFIGDIR (an empty /tmp) at each start, so no run
scans the fonts again."""

import importlib.util
import os
import re
import sys

FAMILY = [
    "sans-serif",
    "Noto Sans",  # Latin, Greek and Cyrillic beyond DejaVu Sans
    "Noto Sans Arabic",
    "Noto Sans Hebrew",
    "Noto Sans Devanagari",
    "Noto Sans Bengali",
    "Noto Sans Tamil",
    "Noto Sans Thai",
    "Noto Sans Armenian",
    "Noto Sans Georgian",
    "Noto Sans CJK SC",  # Chinese, Japanese kana and Korean Hangul
]


def main(cache_dir):
    # Found without importing matplotlib, which reads the file as it loads.
    rc = os.path.join(importlib.util.find_spec("matplotlib").submodule_search_locations[0], "mpl-data", "matplotlibrc")
    with open(rc, encoding="utf-8") as f:
        text = f.read()
    # The commented-out lines of this file are matplotlib's defaults.
    text, n = re.subn(r"(?m)^#font\.family:.*$", "#font.family: " + ", ".join(FAMILY), text)
    if n != 1:
        sys.exit(f"{rc}: expected one #font.family line, found {n}")
    with open(rc, "w", encoding="utf-8") as f:
        f.write(text)

    os.environ["MPLCONFIGDIR"] = cache_dir
    import matplotlib
    import matplotlib.font_manager as fm

    names = {f.name for f in fm.fontManager.ttflist}
    missing = [name for name in FAMILY[1:] if name not in names]
    if missing:
        sys.exit(f"fonts not installed: {missing}")
    if matplotlib.rcParamsDefault["font.family"] != FAMILY:
        sys.exit(f"font.family is {matplotlib.rcParamsDefault['font.family']}")


if __name__ == "__main__":
    main(sys.argv[1])
