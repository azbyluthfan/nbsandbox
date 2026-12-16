# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""The image's fonts and matplotlib's defaults for them (run inside the
runner image: make runner-test). The documents workload draws them."""

import os
import subprocess
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
FONT_CACHE = "/opt/nbsandbox/matplotlib"

# One word per script the image covers.
WORDS = ["Łódź", "Ελληνικά", "Кириллица", "العربية", "עברית", "हिन्दी", "ไทย", "中文", "日本語", "한국어"]

CHART = """
import glob, os, sys, warnings
sys.path.insert(0, %r)
import nbsandbox_runner
nbsandbox_runner.seed_font_cache()
seeded = glob.glob(os.path.join(os.environ["MPLCONFIGDIR"], "fontlist-*.json"))
for path in seeded:
    os.utime(path, (0, 0))  # a rebuilt list would have a new time
import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
import matplotlib.font_manager as fm
with warnings.catch_warnings():
    warnings.simplefilter("error")  # "Glyph ... missing from font(s)" fails
    for reset in (None, matplotlib.rcdefaults, lambda: plt.style.use("default")):
        if reset:
            reset()
        fig, ax = plt.subplots()
        ax.set_title(" ".join(sys.argv[1:]))
        ax.set_xticks(range(len(sys.argv) - 1), sys.argv[1:])
        fig.canvas.draw()
        plt.close(fig)
print(len(seeded), len(fm.fontManager.ttflist), max(os.path.getmtime(p) for p in seeded))
"""


@unittest.skipUnless(os.path.isdir(FONT_CACHE), "needs the runner image")
class FontsTest(unittest.TestCase):
    def test_chart_draws_every_script(self):
        """A chart mixing scripts draws with no missing glyphs, also after
        rcdefaults() and the default style, from the image's font list."""
        with tempfile.TemporaryDirectory() as tmp:
            env = dict(os.environ, MPLCONFIGDIR=os.path.join(tmp, "matplotlib"))
            out = subprocess.run([sys.executable, "-c", CHART % os.path.join(HERE, ".."), *WORDS],
                                 env=env, capture_output=True, text=True, timeout=120)
            self.assertEqual(out.returncode, 0, out.stderr[-2000:])
            seeded, fonts, mtime = out.stdout.split()
            self.assertEqual(int(seeded), 1)  # the image's font list, copied in
            self.assertEqual(float(mtime), 0)  # and used, not rebuilt
            self.assertGreater(int(fonts), 200)  # the Noto fonts, not just matplotlib's own

    def test_fonts_documented_for_reportlab(self):
        """The paths docs/use/results.md names for reportlab."""
        for path in ("/usr/share/fonts/truetype/noto/NotoSans-Regular.ttf",
                     "/usr/share/fonts/truetype/noto/NotoSans-Bold.ttf",
                     "/usr/share/fonts/truetype/noto/NotoSansArabic-Regular.ttf",
                     "/usr/share/fonts/truetype/noto/NotoSansHebrew-Regular.ttf",
                     "/usr/share/fonts/truetype/noto/NotoSansDevanagari-Regular.ttf",
                     "/usr/share/fonts/truetype/noto/NotoSansThai-Regular.ttf",
                     "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc"):
            self.assertTrue(os.path.isfile(path), path)


if __name__ == "__main__":
    unittest.main()
