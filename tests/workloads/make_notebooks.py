# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
"""Generates the workload notebooks in this directory.

The notebooks are the source of truth for tests; this script only makes them
easy to review and regenerate. Run inside the runner image (it has nbformat):

    make workloads
"""

import os

import nbformat
from nbformat.v4 import new_code_cell, new_notebook

HERE = os.path.dirname(os.path.abspath(__file__))


def params_cell(src):
    cell = new_code_cell(src)
    cell.metadata["tags"] = ["parameters"]
    return cell


NOTEBOOKS = {
    # Happy path: parameters, pandas, matplotlib, an artifact.
    "smoke.ipynb": [
        params_cell("region = 'default'\nmonths = 3"),
        new_code_cell("import os, pandas as pd\n"
                      "df = pd.DataFrame({'month': range(1, months + 1), 'value': [m * 10 for m in range(1, months + 1)]})\n"
                      "print('region:', region)\nprint(df)"),
        new_code_cell("import matplotlib\nmatplotlib.use('Agg')\nimport matplotlib.pyplot as plt\n"
                      "out = os.environ['NBSANDBOX_OUTPUT_DIR']\n"
                      "df.plot(x='month', y='value').get_figure().savefig(os.path.join(out, 'chart.png'))\n"
                      "df.to_csv(os.path.join(out, 'summary.csv'), index=False)\nprint('artifacts written')"),
    ],
    # One line per second for 10 s; lines must arrive while the cell runs.
    "stream.ipynb": [
        new_code_cell("import time\nfor i in range(10):\n    print(f'line {i}', flush=True)\n    time.sleep(1)"),
    ],
    # An exception in cell 3 (0-based, counting the user's cells).
    "fail_cell3.ipynb": [
        params_cell("x = 1"),
        new_code_cell("print('cell 1')"),
        new_code_cell("print('cell 2')"),
        new_code_cell("raise ValueError('boom in cell 3')"),
        new_code_cell("print('never runs')"),
    ],
    # Cancel and partial output: cells finish one by one, then a long cell.
    "long.ipynb": [
        new_code_cell("print('cell 0 done')"),
        new_code_cell("print('cell 1 done')"),
        new_code_cell("import time\nfor i in range(120):\n    print(f'tick {i}', flush=True)\n    time.sleep(1)"),
    ],
    # Allocate well past the memory limit, touching every page.
    "oom.ipynb": [
        new_code_cell("import numpy as np\nblocks = []\nfor i in range(64):\n"
                      "    blocks.append(np.ones(64 * 1024 * 1024, dtype=np.uint8))  # 64 MiB, touched\n"
                      "    print(f'allocated {(i + 1) * 64} MiB', flush=True)"),
    ],
    # Start processes until the pids limit refuses.
    "pids.ipynb": [
        new_code_cell("import subprocess\nprocs = []\nwhile True:\n"
                      "    procs.append(subprocess.Popen(['sleep', '300']))\n"
                      "    if len(procs) % 50 == 0:\n        print(len(procs), 'processes', flush=True)"),
    ],
    # Fill /tmp until it is full.
    "tmpfill.ipynb": [
        new_code_cell("chunk = b'x' * (8 * 1024 * 1024)\nwith open('/tmp/fill', 'wb') as f:\n"
                      "    for i in range(10_000):\n        f.write(chunk)\n        f.flush()"),
    ],
    # Parameters + an uploaded CSV in, a summary CSV artifact out.
    "f1_params_csv.ipynb": [
        params_cell("region = 'all'\nmonths = 12"),
        new_code_cell("import os, pandas as pd\n"
                      "df = pd.read_csv('data/sales.csv')\n"
                      "if region != 'all':\n    df = df[df['region'] == region]\n"
                      "df = df[df['month'] <= months]\n"
                      "summary = df.groupby('region', as_index=False)['value'].sum()\n"
                      "summary.to_csv(os.path.join(os.environ['NBSANDBOX_OUTPUT_DIR'], 'summary.csv'), index=False)\n"
                      "print(f'region={region} months={months} rows={len(df)}')\nprint(summary.to_string(index=False))"),
    ],
    # The notebook succeeds but HTML rendering fails (a folder sits where
    # output.html would be written).
    "render_fail.ipynb": [
        new_code_cell("import os\n"
                      "os.makedirs(os.path.join(os.environ['NBSANDBOX_OUTPUT_DIR'], '..', 'output.html'), exist_ok=True)\n"
                      "print('blocked output.html')"),
    ],
    # A burst of 20,000 lines of 200 bytes (4 MB) in a few seconds, to
    # fill a slow viewer's buffers.
    "burst.ipynb": [
        new_code_cell("pad = 'x' * 190\nfor i in range(1, 20001):\n    print(f'{i:06d} {pad}')"),
    ],
    # A fixed amount of single-threaded CPU work (the fairness baseline).
    "cpu_fixed.ipynb": [
        params_cell("iterations = 30_000_000"),
        new_code_cell("import time\nstart = time.process_time()\nt0 = time.time()\nacc = 0\n"
                      "for i in range(iterations):\n    acc = (acc + i * i) % 1_000_003\n"
                      "print(f'cpu_fixed wall={time.time() - t0:.3f}s cpu={time.process_time() - start:.3f}s acc={acc}')"),
    ],
    # Try to use every core for `seconds`.
    "cpu_hog.ipynb": [
        params_cell("seconds = 40"),
        new_code_cell("import multiprocessing as mp, os, time\n"
                      "def spin(deadline):\n    x = 0\n    while time.time() < deadline:\n        x += 1\n"
                      "n = (os.cpu_count() or 2) * 2\ndeadline = time.time() + seconds\n"
                      "ps = [mp.Process(target=spin, args=(deadline,)) for _ in range(n)]\n"
                      "[p.start() for p in ps]\n[p.join() for p in ps]\nprint(f'hogged with {n} processes')"),
    ],
    # A cell that never ends (after one that does, for partial output).
    "infinite.ipynb": [
        new_code_cell("print('before the loop', flush=True)"),
        new_code_cell("while True:\n    pass"),
    ],
    # Print 200-byte lines as fast as possible for `seconds`.
    "endless_print.ipynb": [
        params_cell("seconds = 25"),
        new_code_cell("import time\npad = 'x' * 190\ni = 0\nend = time.time() + seconds\n"
                      "while time.time() < end:\n    i += 1\n    print(f'{i:09d} {pad}')"),
    ],
    # A notebook function: nested parameters in, a value out through the
    # nbsandbox module, a model file read from the published bundle, and a
    # contract for both (the contract goes in the notebook's metadata: see
    # METADATA below). "fail": true makes it raise; "bad_output": true
    # returns a value the output contract rejects.
    "forecast_fn.ipynb": [
        params_cell("region = 'jakarta'\ncfg = {'months': 3, 'include': ['sales']}\nfail = False\nbad_output = False"),
        new_code_cell("import nbsandbox, pandas as pd\n"
                      "with open('models/model.txt') as f:\n    model = f.read().strip()\n"
                      "if fail:\n    raise ValueError('asked to fail')\n"
                      "months = cfg['months']\n"
                      "df = pd.DataFrame({'month': range(1, months + 1), 'value': [m * 1.5 for m in range(1, months + 1)]})\n"
                      "print('model', model, 'region', region, 'exact params', nbsandbox.parameters(), flush=True)"),
        new_code_cell("if bad_output:\n    nbsandbox.output({'oops': True})\n"
                      "else:\n    nbsandbox.output({'region': region, 'model': model, 'forecast': df['value'],"
                      " 'table': df, 'echo': nbsandbox.parameters()})"),
    ],
    # Crash the kernel in C code.
    "crash.ipynb": [
        new_code_cell("print('about to crash', flush=True)"),
        new_code_cell("import ctypes\nctypes.string_at(0)"),
    ],
    # The document libraries in the runner image: a deck, a Word document,
    # two workbooks, a PDF and two charts as artifacts; the PDF read back.
    # Then the image's fonts: a chart and a PDF in many scripts.
    "documents.ipynb": [
        params_cell("title = 'Quarterly report'"),
        new_code_cell("""\
import os, pandas as pd
import matplotlib
matplotlib.use('Agg')
import matplotlib.pyplot as plt
import seaborn as sns

out = os.environ['NBSANDBOX_OUTPUT_DIR']
df = pd.DataFrame({'month': ['Jan', 'Feb', 'Mar', 'Apr'], 'revenue': [120, 135, 128, 160], 'units': [12, 14, 13, 17]})

fig, ax = plt.subplots(figsize=(6, 3.5))
ax.bar(df['month'], df['revenue'])
ax.set_title('Revenue per month – café sales')
chart = os.path.join(out, 'chart.png')
fig.savefig(chart, dpi=120, bbox_inches='tight')
plt.close(fig)

# seaborn's theme names its own fonts; the image's keep every script.
sns.set_theme(style='whitegrid', font=matplotlib.rcParamsDefault['font.family'])
ax = sns.barplot(data=df, x='month', y='units')
ax.set_title('Units per month')
ax.figure.savefig(os.path.join(out, 'seaborn.png'), dpi=120, bbox_inches='tight')
plt.close(ax.figure)"""),
        new_code_cell("""\
from pptx import Presentation
from pptx.util import Inches

prs = Presentation()
slide = prs.slides.add_slide(prs.slide_layouts[0])  # title slide
slide.shapes.title.text = title
slide.placeholders[1].text = 'Built in an nbsandbox run'
slide = prs.slides.add_slide(prs.slide_layouts[5])  # title only
slide.shapes.title.text = 'Revenue'
slide.shapes.add_picture(chart, Inches(1), Inches(1.5), width=Inches(8))
prs.save(os.path.join(out, 'deck.pptx'))"""),
        new_code_cell("""\
from docx import Document

doc = Document()
doc.add_heading(title, level=1)
doc.add_paragraph('Revenue grew in April.')
table = doc.add_table(rows=1, cols=len(df.columns))
table.style = 'Table Grid'
for cell, name in zip(table.rows[0].cells, df.columns):
    cell.text = name
for row in df.itertuples(index=False):
    for cell, value in zip(table.add_row().cells, row):
        cell.text = str(value)
doc.save(os.path.join(out, 'report.docx'))"""),
        new_code_cell("""\
from openpyxl import Workbook
import xlsxwriter

wb = Workbook()
ws = wb.active
ws.title = 'Sales'
ws.append(list(df.columns))
for row in df.itertuples(index=False):
    ws.append(list(row))
ws['A6'], ws['B6'] = 'Total', '=SUM(B2:B5)'
wb.save(os.path.join(out, 'workbook.xlsx'))

wb = xlsxwriter.Workbook(os.path.join(out, 'chart.xlsx'))
ws = wb.add_worksheet('Sales')
ws.write_row(0, 0, list(df.columns))
for i, row in enumerate(df.itertuples(index=False), start=1):
    ws.write_row(i, 0, list(row))
column = wb.add_chart({'type': 'column'})
column.add_series({'name': 'revenue', 'categories': ['Sales', 1, 0, 4, 0], 'values': ['Sales', 1, 1, 4, 1]})
ws.insert_chart('E2', column)
wb.close()"""),
        new_code_cell("""\
from reportlab.lib.pagesizes import A4
from reportlab.lib.styles import getSampleStyleSheet
from reportlab.lib.units import cm
from reportlab.platypus import Image, Paragraph, SimpleDocTemplate, Spacer, Table

styles = getSampleStyleSheet()
pdf = os.path.join(out, 'report.pdf')
SimpleDocTemplate(pdf, pagesize=A4).build([
    Paragraph(title, styles['Title']),
    Paragraph('Revenue grew in April – café sales, Rp 1.000.', styles['Normal']),
    Spacer(1, 0.5 * cm),
    Table([list(df.columns)] + df.astype(str).values.tolist()),
    Image(chart, width=15 * cm, height=8.75 * cm),
])"""),
        new_code_cell("""\
import warnings
from reportlab.lib.styles import ParagraphStyle
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.cidfonts import UnicodeCIDFont
from reportlab.pdfbase.ttfonts import TTFont

# A word in each script, with the font a PDF draws it in: Noto from the
# image (TrueType), or one of reportlab's CID fonts for Chinese, Japanese
# and Korean (the image's Noto CJK has PostScript outlines reportlab can't embed).
words = [('Łódź', 'NotoSans'), ('Ελληνικά', 'NotoSans'), ('Кириллица', 'NotoSans'),
         ('العربية', 'NotoSansArabic'), ('עברית', 'NotoSansHebrew'), ('हिन्दी', 'NotoSansDevanagari'),
         ('ไทย', 'NotoSansThai'), ('中文', 'STSong-Light'), ('日本語', 'HeiseiKakuGo-W5'), ('한국어', 'HYGothic-Medium')]

# Every character drawn from some font: matplotlib warns "Glyph … missing
# from font(s)" for each it can't. With the image's defaults, and with
# seaborn's theme given them.
matplotlib.rcdefaults()
with warnings.catch_warnings(record=True) as caught:
    warnings.simplefilter('always')
    fig, ax = plt.subplots(figsize=(8, 4))
    ax.barh([w for w, _ in words], range(1, len(words) + 1))
    ax.set_title(' '.join(w for w, _ in words[:5]))
    fig.savefig(os.path.join(out, 'scripts.png'), dpi=100, bbox_inches='tight')
    plt.close(fig)
    sns.set_theme(font=matplotlib.rcParamsDefault['font.family'])
    ax = sns.barplot(x=[w for w, _ in words], y=range(len(words)))
    ax.figure.canvas.draw()
    plt.close(ax.figure)
glyph_warnings = [str(w.message) for w in caught if 'missing from font' in str(w.message)]

noto = '/usr/share/fonts/truetype/noto/'
glyphs_missing = []
for name in sorted({f for _, f in words if f.startswith('Noto')}):
    font = TTFont(name, noto + name + '-Regular.ttf')
    pdfmetrics.registerFont(font)
    glyphs_missing += [c for w, f in words if f == name for c in w if ord(c) not in font.face.charToGlyph]
for name in sorted({f for _, f in words if not f.startswith('Noto')}):
    pdfmetrics.registerFont(UnicodeCIDFont(name))
scripts_pdf = os.path.join(out, 'scripts.pdf')
SimpleDocTemplate(scripts_pdf, pagesize=A4).build(
    [Paragraph(' '.join(f'<font name="{f}">{w}</font>' for w, f in words), ParagraphStyle('w', fontName='NotoSans', fontSize=14, leading=20))])"""),
        new_code_cell("""\
import nbsandbox
from docx import Document
from openpyxl import load_workbook
from pptx import Presentation
from pypdf import PdfReader

text = PdfReader(pdf).pages[0].extract_text()
assert title in text and 'café' in text, text
# reportlab lays right-to-left text out left to right: Arabic and Hebrew
# come back reversed.
scripts_text = PdfReader(scripts_pdf).pages[0].extract_text()
files = sorted(os.listdir(out))
print('artifacts:', files)
nbsandbox.output({
    'files': files,
    'slides': len(Presentation(os.path.join(out, 'deck.pptx')).slides),
    'docx_tables': len(Document(os.path.join(out, 'report.docx')).tables),
    'xlsx_total': load_workbook(os.path.join(out, 'workbook.xlsx'))['Sales']['B6'].value,
    'pdf_pages': len(PdfReader(pdf).pages),
    'pdf_title': title in text,
    'glyph_warnings': glyph_warnings,
    'pdf_glyphs_missing': glyphs_missing,
    'pdf_words_missing': [w for w, _ in words if w not in scripts_text and w[::-1] not in scripts_text],
})"""),
    ],
}


# Extra notebook metadata (the nbsandbox contract).
METADATA = {
    "forecast_fn.ipynb": {"nbsandbox": {"contract": {
        "input": {"type": "object", "required": ["region"], "properties": {
            "region": {"type": "string", "minLength": 1},
            "cfg": {"type": "object", "properties": {"months": {"type": "integer", "minimum": 1, "maximum": 24}}},
            "fail": {"type": "boolean"}, "bad_output": {"type": "boolean"}}},
        "output": {"type": "object", "required": ["region", "forecast"], "properties": {
            "forecast": {"type": "array", "items": {"type": "number"}}}},
    }}},
}


def main():
    for name, cells in NOTEBOOKS.items():
        nb = new_notebook(cells=cells)
        nb.metadata["kernelspec"] = {"name": "python3", "display_name": "Python 3", "language": "python"}
        nb.metadata.update(METADATA.get(name, {}))
        nbformat.validate(nb)
        with open(os.path.join(HERE, name), "w") as f:
            nbformat.write(nb, f)
        print("wrote", name)


if __name__ == "__main__":
    main()
