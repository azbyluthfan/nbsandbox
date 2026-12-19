[Docs](../README.md) › [Get started](README.md) › Tour: the web editor

# A Tour of nbsandbox

A walk through what nbsandbox does, screen by screen: first the web editor, then the same things through the API, the way another service uses it. Every screenshot and every output below is real, taken from the development stack (`make up`) with the example notebooks in [examples/notebooks](../../examples/notebooks). `make tour` retakes the screenshots (`TOUR_ONLY=sessions` only those of the live session, steps 13 to 15; `TOUR_ONLY=reports` steps 21 to 24, `TOUR_ONLY=rendered` steps 25 and 26). Step 21's image comes from a catalog with an image named `reports`: [scripts/tour/run.sh](../../scripts/tour/run.sh) says how the stack was started.

The example is a small sales analysis: [sales_report.ipynb](../../examples/notebooks/sales_report.ipynb) reads `data/sales.csv`, summarises one region's last few months, returns the totals as JSON and writes a CSV file; [sales_by_month.ipynb](../../examples/notebooks/sales_by_month.ipynb) sends the same numbers month by month as it computes them.

## Part 1: the web editor

The web UI ships with nbsandboxd. With `make up` it runs on http://127.0.0.1:8090 without sign-in: it acts as whichever user you pick. A deployment serves it with sign-in instead ([auth/web-ui-sign-in.md](../auth/web-ui-sign-in.md)), and the user picker becomes the signed-in user's name and **Sign out**. Everything it does goes through the same API as any client.

### 1. Spaces

![The list of spaces](../images/tour/01-spaces.png)

A **space** holds notebooks, data files and runs. It belongs to the user who made it (here `alice`, picked at the top right); nobody else can see it, list it or guess its contents unless she shares it ([step 20](#20-sharing-a-space)).

### 2. A space

![The sales analysis space: its notebooks, recent runs and files](../images/tour/02-space.png)

The space overview: its notebooks with their last run, and its files. The tree on the left is the same. Files are uploaded here, or through the API; their contents are stored in object storage, once each, however many files share them.

### 3. The notebook editor

![A notebook open in the editor](../images/tour/03-editor.png)

Notebooks are edited cell by cell, with syntax highlighting. The **Run** bar at the top takes the run's parameters as JSON: they replace the values in the cell tagged `parameters`. The collapsed **Contract** panel holds the notebook's input and output schemas, which are checked before a run starts and after it ends.

### 4. Completion from the runner image

![Typing pd.read_ lists pandas' read functions with signatures and docs](../images/tour/04-completion.png)

Completion knows the packages installed in the runner image, the exact versions notebooks run with: typing `pd.read_` lists pandas' readers, each with its signature and the first line of its documentation. The index is built into the image when it is built, so it always matches.

### 5. Documentation on hover

![Hovering read_csv shows its signature and summary](../images/tour/05-hover.png)

Hovering a name shows its signature and summary.

### 6. A run, followed live

![The run page while the notebook works: the log as it is written](../images/tour/06-run-live.png)

Pressing **Run** (here with `{"region": "bandung", "months": 4}`) starts a **run**: a fresh container with no network, its own copy of the space's files, and fixed limits on memory, CPU, processes and time. The log arrives line by line as the notebook writes it.

### 7. The result

![The finished run: log, returned value, usage and downloads](../images/tour/07-run-result.png)

When it ends: the status, the value the notebook returned with `nbsandbox.output(...)`, how long it took and how much memory and CPU it used, the executed notebook, a rendered HTML copy, the log, and the **artifacts**, the files it wrote to its output folder (here `monthly.csv`). A failure says which cell failed and why, and whether it was the notebook's fault or the platform's.

### 8. The rendered notebook

![The executed notebook rendered as HTML, with the parameters cell papermill added](../images/tour/08-rendered.png)

The executed notebook as HTML: the run's parameters appear in their own cell after the defaults. It is served in a sandbox where no script can run, whatever the notebook printed.

### 9. Publishing as a function

![The publish dialog: function name and the files to include](../images/tour/09-publish.png)

A notebook becomes a **function** that other services call with JSON. Publishing copies the saved notebook and the files you pick into an immutable **version**: editing the notebook or its data afterwards changes nothing for callers until you publish again.

### 10. The function

![The function page: a form built from the contract, a ready-to-use curl command and the contract](../images/tour/10-function.png)

The function's page builds a form from the input contract (`region` is one of three values; `months` is 1 to 12), and shows the `curl` command a service would use.

### 11. Calling it

![A call from the form: succeeded, with the returned JSON](../images/tour/11-function-call.png)

Each call runs in its own fresh container, read-only, from the published version. Calls to the same function run side by side.

### 12. Runs and calls

![The runs panel: the run and the call, each with status and duration](../images/tour/12-runs.png)

The **Runs** panel lists the space's runs and function calls, newest first, live.

### 13. A live session

![Cells run in a session: the DataFrame shown as a table under the printed text](../images/tour/13-session.png)

A run starts from scratch every time. While writing a notebook, **Start session** gives it a live kernel instead ([use/sessions.md](../use/sessions.md)): cells run one at a time (the play button or Shift-Enter), and the variables stay between them, so changing one cell doesn't run everything again. A session is held to the same isolation as a run: no network, the same limits, only its own space's files. It opens in about two seconds; after that a small cell answers in milliseconds ([perf/runs-and-sessions.md](../perf/runs-and-sessions.md#interactive-sessions)). Read-write sessions save the files the kernel writes back to the space, every few minutes and at the end; read-only sessions can't change them.

### 14. Completion from the live objects

![Typing mine[" lists the DataFrame's columns, with what the kernel knows about it](../images/tour/14-session-completion.png)

With a session, completion asks the kernel itself, so it knows the real objects: `mine["` lists the DataFrame's columns, which no index built ahead of time could know.

### 15. The variables

![The variables panel: each name with its type, shape and value; a DataFrame's columns](../images/tour/15-variables.png)

**Variables** lists what the kernel holds, refreshed after every cell. **End session** stops the kernel; one with no cell running and nobody connected ends by itself after 30 minutes (`sessions.idle`).

### 16. Your connections

![The Connections page: a PostgreSQL connection and an HTTP API, where each points, their secrets never shown](../images/tour/16-connections.png)

Where the operator turns them on, **Connections** holds your databases, buckets and APIs ([connect/overview.md](../connect/overview.md)). You give each one's address and credential once; the secret goes to nbsandbox's secret provider and is never shown again.

### 17. A space's names for them

![A space's Connections table: the names crm and events, the environments dev and prod, the connection each means](../images/tour/17-space-connections.png)

A space gives each connection a short name, per environment, so the same notebook reads development or production data: `nbsandbox.sql("SELECT … FROM crm.orders")`, or calls an API: `nbsandbox.http("events").get("orders")`. A run never sees the credential: a fetcher beside it reads the source, or adds the credential to the notebook's requests.

### 18. What a run uses

![A run's page: memory against its limit, CPU, and disk written, charted live](../images/tour/18-run-usage.png)

A run's page names the worker it runs on and charts its memory (against its limit), CPU and disk writes, every few seconds while it runs and kept afterwards. This is `compute_demo.ipynb` from the examples, which uses each in turn.

### 19. The workers

![The Compute page: each worker, its runs and sessions of its capacity, and what they use now](../images/tour/19-compute.png)

**Compute** lists the workers that run notebooks and sessions: their state, how many runs and sessions each holds of what it can take, the memory and CPU those use against what they reserve, and what they run on ([deploy/scaling.md](../deploy/scaling.md)). Every signed-in user sees the counts; administrators also see whose runs and sessions are on each.

### 20. Sharing a space

![A space's Members section: alice, its creator; carol with write; the group basic:analysts with read; a field to grant a caller or a group a role](../images/tour/20-members.png)

A space's **Members** lists who works in it. Its owners grant others `read`, `write` or `owner`, by caller ID or to a **group** from the identity provider (here `basic:analysts`, a group of users.yaml), so a team's members get access as they join it ([use/sharing.md](../use/sharing.md)). Everyone sees every run in the space, and each member reads data with their own connections under the space's names.

### 21. A space on its own image, deleted when unused

![The quarterly reports space: Expires in 30 days if unused, Image reports, and a weekly schedule](../images/tour/21-space-image.png)

A second space, for reports. Its header says two things the first one doesn't:
- **Image reports:** its runs and sessions use an image the operator offers beside the runner image, built `FROM` it with what a team needs ([use/images.md](../use/images.md)). An owner changes it with **Change**; the operator's catalog lists what there is.
- **Expires in 30 days if unused:** it is deleted after 30 days without a run, a session or a change, as an agent app's spaces are ([use/spaces-and-files.md](../use/spaces-and-files.md#expiry)).

### 22. A schedule

![The weekly-deck schedule: what it runs, when (0 7 * * 1 in Asia/Jakarta), as whom, its parameters and next fires](../images/tour/22-schedule.png)

**Schedules** run a notebook or call a function at set times, as the person who made them: here [sales_deck.ipynb](../../examples/notebooks/sales_deck.ipynb) every Monday at 07:00 Jakarta time, with its own parameters. **Fire now** tries it without moving the next fire; **Pause** stops it until resumed ([use/schedules.md](../use/schedules.md)).

### 23. A deck, previewed

![A finished run's artifacts, sales.pptx and sales.xlsx, with the deck previewed slide by slide](../images/tour/23-deck-preview.png)

The runner image has the libraries for the documents people ask for (PowerPoint, Word, Excel, PDF and their charts). This run built a deck with a chart per region and a workbook, as its artifacts; **Preview** shows a deck's slides, a workbook's sheets, a PDF or an image without leaving the page ([use/results.md](../use/results.md#building-documents)).

### 24. A connection runs may write through

![Changing crm-prod: access Read and write, the tables runs may append to, the schemas they may create tables in, the tables they may upsert into](../images/tour/24-connection-writes.png)

A connection can also be **writable**: its owner lists the only tables runs may append to, the schemas they may create tables in, and the tables they may upsert into. A notebook then writes results back with `nbsandbox.append`, `nbsandbox.create_table` or `nbsandbox.upsert`, through its fetcher, and each write is recorded on the run and in the audit log ([connect/writes.md](../connect/writes.md)).

### 25. A Markdown file, rendered

![The quarterly reports space's README.md rendered: a heading, a table of its notebooks, and a Mermaid diagram of how the reports are made](../images/tour/25-markdown.png)

Markdown and HTML files open rendered: Markdown in GitHub's flavour, with tables, task lists and Mermaid diagrams (a ```` ```mermaid ```` block). **Edit** switches to the editor; **Preview** shows the text rendered again, unsaved changes included. Reports, READMEs and the notes an agent writes are readable as they are meant to be ([use/web-ui.md](../use/web-ui.md)).

### 26. An interactive chart

![A run of charts.ipynb: its artifacts chart.html, chart.png and chart.vl.json, with chart.html previewed as an interactive line chart of sales by region](../images/tour/26-chart-preview.png)

The runner image has Altair (Vega-Lite): [charts.ipynb](../../examples/notebooks/charts.ipynb) saves one chart as a self-contained HTML page, a PNG and its spec. **Preview** on the HTML page shows the chart live, with its tooltips and legend. An HTML file runs its own scripts here, in a sandbox that can't load anything from the network or reach nbsandbox, so a chart works when its libraries are inside the page (`inline=True`) ([use/results.md](../use/results.md#building-documents)).

Next: [part 2, the API](tour-api.md).
