[Docs](../README.md) › [Use](README.md) › Results and live logs

# Results and live logs

The examples use `scripts/nbsandbox.sh`, set up as in [Using nbsandbox](README.md).

| Status | Meaning | Whose fault |
|---|---|---|
| `queued`, `running` | not finished | |
| `succeeded` | every cell ran | |
| `failed` | a cell raised an exception (see `result.error`), a resource limit was hit, or the returned value was invalid (`output_invalid`, `output_too_large`) | notebook |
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

**Fonts.** The image has no system fonts. Decks, Word documents and workbooks name their fonts and the program that opens them draws the text, so they look as usual. In what the run draws itself:
- **reportlab's built-in fonts** (Helvetica, Times, Courier) cover Western European text only: `Łódź` or `東京` comes out as black boxes. For other Latin, Greek or Cyrillic text, register the DejaVu font matplotlib ships: `pdfmetrics.registerFont(TTFont("DejaVuSans", os.path.join(matplotlib.get_data_path(), "fonts/ttf/DejaVuSans.ttf")))`.
- **Charts** use DejaVu Sans, which has no Chinese, Japanese or Korean characters (they come out as empty boxes, with a warning).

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

---

Using nbsandbox: [Spaces and files](spaces-and-files.md) · [Runs](runs.md) · **Results and live logs** · [The web UI](web-ui.md)
