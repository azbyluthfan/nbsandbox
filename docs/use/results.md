[Docs](../README.md) › [Use](README.md) › Results and live logs

# Results and live logs

The examples use `scripts/nbsandbox.sh`, set up as in [Using nbsandbox](README.md).

| Status | Meaning | Whose fault |
|---|---|---|
| `queued`, `running` | not finished | |
| `succeeded` | every cell ran | |
| `failed` | a cell raised an exception (see `result.error`), a resource limit was hit, or the returned value was invalid (`output_invalid`, `output_too_large`); or, before any code ran, the space's packages failed to build (`packages`) or a per-run credential would expire before the time limit (`credential_expired`) | notebook; caller for the last two |
| `oom` | memory limit reached | notebook |
| `kernel_died` | the kernel crashed | notebook |
| `timeout` | time limit reached | notebook |
| `cancelled` | you cancelled it | caller |
| `interrupted` | nbsandboxd or Docker stopped mid-run | platform: try again |
| `platform_error` | the run couldn't be started or finished (e.g. a missing runner image) | platform: ask the operator |

```bash
scripts/nbsandbox.sh runs get "$ID" "$RUN"        # status, result, usage, error
```

`result.error.cell_index` is **0-based and counts the cells of your notebook** as you uploaded it (the parameters cell papermill adds isn't counted). A Python script has no cells: it is null, and the message names the script's line ([runs.md](runs.md#python-scripts)). `result.usage` has duration, peak memory and CPU time, and `phases_seconds`: where the run's time went (waiting in the queue, starting the container and the kernel, your cells, rendering), for when a run seems slow to start.

Outputs, for any run that got as far as running:
- **`output.ipynb`:** the executed notebook. For a failed, `oom` or `timeout` run it holds the cells that completed (`result.partial: true`). Stored cell output is capped at 5 MiB in total; beyond that a note replaces further output. The full console output is in the log.
- **`output.html`:** the rendered notebook (`result.rendered`). It opens in the browser under a sandbox policy: no scripts run and it can't reach anything else.
- **Artifacts:** files the notebook wrote into the folder named by the `NBSANDBOX_OUTPUT_DIR` environment variable (the run's own `artifacts/` folder). They're listed under `/artifacts` and kept with the run. Files written anywhere else in the space (when it is writable) become ordinary space files. `POST .../runs/{id}/promote` with `{"artifact": "model.pkl", "to": "models/model.pkl"}` copies an artifact into the space's files.
- **Result:** `GET .../runs/{id}/result` gives the value returned with `nbsandbox.output` for a succeeded run, or an error object with the reasons (kind, fault, `retryable`, failing cell, who cancelled) for any other status.
- **Log:** `GET …/log`, the console output (stdout and stderr), capped at 10 MiB (`result.log_truncated`).

Runs are deleted automatically after 30 days by default (`runs.retention`), or by you with `DELETE …/runs/{run_id}`.

## Building documents

The runner image has libraries for the files people ask for, so a run can build them with custom packages off: **python-pptx** (PowerPoint), **python-docx** (Word), **openpyxl** and **xlsxwriter** (Excel), **reportlab** (PDF), **pypdf** (reading, merging and splitting PDFs), and **matplotlib** and **seaborn** for the charts in them. Write the files to `NBSANDBOX_OUTPUT_DIR` and they are the run's artifacts, to download or promote into the space:

```python
import os
from pptx import Presentation
from reportlab.lib.pagesizes import A4
from reportlab.platypus import SimpleDocTemplate, Paragraph
from reportlab.lib.styles import getSampleStyleSheet

out = os.environ["NBSANDBOX_OUTPUT_DIR"]

deck = Presentation()
slide = deck.slides.add_slide(deck.slide_layouts[0])
slide.shapes.title.text = "Quarterly report"
deck.save(os.path.join(out, "report.pptx"))

SimpleDocTemplate(os.path.join(out, "report.pdf"), pagesize=A4).build(
    [Paragraph("Quarterly report", getSampleStyleSheet()["Title"])])
```

A chart goes into a deck, a Word document or a PDF as a PNG: save the matplotlib figure into `out` first, then `slide.shapes.add_picture(...)`, `doc.add_picture(...)` or reportlab's `Image(...)`. [tests/workloads/documents.ipynb](../../tests/workloads/documents.ipynb) builds one of each.

**Interactive charts.** The image has **Altair** (Vega-Lite) and **vl-convert**. An Altair chart is a spec: a short JSON document that says what to draw, easy to read and change. Save it as one HTML page for an interactive view (tooltips, zoom, a legend that picks a series), and as PNG, SVG or PDF for a deck, a Word document or a PDF:

```python
import os
import altair as alt
import pandas as pd

alt.renderers.enable("svg")  # the notebook shows a static SVG
out = os.environ["NBSANDBOX_OUTPUT_DIR"]
sales = pd.read_csv("data/sales.csv")
chart = alt.Chart(sales).mark_line(point=True).encode(
    x="month:O", y="amount:Q", color="region:N", tooltip=["region", "month", "amount"])

chart.save(os.path.join(out, "chart.html"), inline=True)  # the page and the Vega libraries, about 900 KB
chart.save(os.path.join(out, "chart.png"), scale_factor=2)  # or .svg, .pdf
with open(os.path.join(out, "chart.vl.json"), "w") as f:
    f.write(chart.to_json())  # the spec alone
```

- **Runs have no network.** Without `inline=True` the page loads the Vega libraries from a CDN, and draws nothing where the CDN can't be reached; with it, the libraries are in the page (vl-convert supplies them), so it opens anywhere, offline too.
- **In the notebook**, Altair's default display also loads the libraries from a CDN, and `output.html` runs no scripts: `alt.renderers.enable("svg")` (or `"png"`) shows the chart as an image instead.
- **vl-convert draws the images** itself, with no browser: saving a PNG takes a fraction of a second.
- **In the web UI**, **Preview** on the HTML page shows the chart live (its scripts run in a sandbox with no network, so the libraries must be inside the page), and Markdown files a run writes are shown rendered ([tour, step 26](../start/tour.md#26-an-interactive-chart)).

[examples/notebooks/charts.ipynb](../../examples/notebooks/charts.ipynb) saves one chart in all three forms.

**Converting Office files and HTML to PDF** needs LibreOffice or WeasyPrint, which the runner image doesn't have. Your operator can offer an image with both ([images.md](images.md); for operators, [operate/images.md](../operate/images.md#example-a-documents-image)).

**Fonts.** The image has the Noto fonts: every script but Chinese, Japanese and Korean in `/usr/share/fonts/truetype/noto/` (TrueType: `NotoSans-Regular.ttf`, `NotoSans-Bold.ttf`, `NotoSansArabic-Regular.ttf`, `NotoSansHebrew-Regular.ttf`, `NotoSansDevanagari-Regular.ttf`, `NotoSansThai-Regular.ttf`, `NotoSerif-Regular.ttf` and so on), and Noto Sans CJK (regular weight only) for those, in `/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc`. Decks, Word documents and workbooks name their fonts and the program that opens them draws the text, so they look as usual. In what the run draws itself:
- **Charts** (matplotlib, seaborn) draw any of these scripts, mixed in one label: the default font is DejaVu Sans as before, and each character it lacks comes from a Noto font (`rcParams["font.family"]` lists them), shaped and right to left where the script needs it. Chinese, Japanese and Korean use Noto Sans CJK SC's forms; to prefer another region's, put its family first: `plt.rcParams["font.family"] = ["Noto Sans CJK JP", *plt.rcParams["font.family"]]` (or `KR`, `TC`, `HK`). seaborn's `set_theme()` replaces the list with its own fonts, so give it the image's: `sns.set_theme(font=matplotlib.rcParamsDefault["font.family"])`.
- **reportlab's built-in fonts** (Helvetica, Times, Courier) cover Western European text only: `Łódź` or `東京` comes out as black boxes. Register a Noto font and name it, per paragraph or per run with `<font name="…">`:

```python
from reportlab.lib.styles import ParagraphStyle
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.cidfonts import UnicodeCIDFont
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.platypus import Paragraph

noto = "/usr/share/fonts/truetype/noto/"
pdfmetrics.registerFont(TTFont("NotoSans", noto + "NotoSans-Regular.ttf"))   # Latin, Greek, Cyrillic
pdfmetrics.registerFont(TTFont("NotoSansThai", noto + "NotoSansThai-Regular.ttf"))
pdfmetrics.registerFont(UnicodeCIDFont("STSong-Light"))  # Chinese; HeiseiKakuGo-W5 Japanese, HYGothic-Medium Korean
style = ParagraphStyle("body", fontName="NotoSans", fontSize=11)
Paragraph('Łódź, Ελληνικά, Кириллица, <font name="NotoSansThai">ไทย</font>, <font name="STSong-Light">中文</font>', style)
```

  reportlab can't embed Noto Sans CJK (its outlines are PostScript, which reportlab refuses): for Chinese, Japanese and Korean use its CID fonts as above, which PDF viewers draw with their own fonts. reportlab also doesn't shape text: Arabic and Hebrew come out unjoined and left to right, and Devanagari and other Indic scripts without their ligatures. For those, draw the text with matplotlib (it shapes them) and place the image.

## Live logs

`GET …/log/stream` is a Server-Sent Events stream:
- **Event `line`:** one per line of console output. Its `id` is the line number.
- **Order:** lines already written come first, then live lines.
- **Event `done`:** carries the final status, and the stream ends.

```bash
curl -N -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" "$NBSANDBOX_URL/v1/spaces/$ID/runs/$RUN/log/stream"
```

- **Reconnect:** send `Last-Event-ID: <last id you got>` (browsers do this on their own) and the stream continues with no gap and no duplicates.
- **Slow viewers:** a viewer reads at its own pace and is not disconnected; it gets every line once it reads again. (Clients should still handle the older `dropped` event by reconnecting.)
- **Event `shutdown`:** the server is restarting. Reconnect later.
- **Effect on the run:** none. A slow or disconnected viewer never slows it down.

A notebook's output appears when Python writes it. Use `print(..., flush=True)` for progress lines that should show up immediately.
