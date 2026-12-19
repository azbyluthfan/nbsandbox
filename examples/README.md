# Examples: another app calling nbsandbox

Small, complete clients showing what an application does to run notebooks in nbsandbox. Each one:

1. authenticates (a bearer token from your identity provider, or basic auth in development);
2. creates a space and uploads a notebook and the data it reads;
3. starts a run with parameters, with an `Idempotency-Key` so a retry can't start it twice;
4. waits for the run and prints what the notebook returned (`nbsandbox.output`).

| Example | Waits with | Also shows |
|---|---|---|
| [python/run_notebook.py](python/run_notebook.py) (`requests`) | long-polling: `GET …/result?wait=50s` | exchanging a user's token for an nbsandbox token (Entra ID On-Behalf-Of), downloading an artifact, publishing the notebook as a function and calling it, calling a function that streams its output |
| [go/runnotebook](go/runnotebook/main.go) (standard library) | the result stream (`GET …/result` as Server-Sent Events) | reading SSE without a library; items of a streamed output as they arrive (`-stream`), resuming with `Last-Event-ID` |
| [go/grpcclient](go/grpcclient/main.go) (gRPC, the generated client) | `FollowRunResult` | uploading in chunks over a client stream; `-stream` as above |

[python/shared_space.py](python/shared_space.py) (`requests`) shows two people in one space ([docs/use/sharing.md](../docs/use/sharing.md)): the owner shares it with a member (write), the member finds it among theirs and runs a notebook, the owner sees that run and lowers the member to read (who can then look but not run), and the member leaves.

[python/for_your_users.py](python/for_your_users.py) (`requests`) is a backend running notebooks for its users ([docs/connect/per-run-credentials.md](../docs/connect/per-run-credentials.md)): with the user's token it creates their space with its own app as a member, in one retry-safe call; the app's connection to an API takes each run's own credential; it starts a run with the user's token, which the API sees and the notebook never does; a retry with a refreshed token returns the same run; a token that would expire before the run's time limit fails the run before any code runs; and it lists the run sizes the operator offers. It calls httpbin.org's `/bearer` ([notebooks/as_the_user.ipynb](notebooks/as_the_user.ipynb)), so connections must be on with `httpbin.org` allowed.

One more works with a notebook's live kernel instead of runs, as the web editor does ([docs/use/sessions.md](../docs/use/sessions.md)): [python/interactive_session.py](python/interactive_session.py) (`requests`, `websocket-client`) opens the notebook's session, connects to its WebSocket (Jupyter messages as JSON), runs cells whose variables stay between them, asks the kernel for a DataFrame's columns and a function's docs, stops a long cell, saves a file the kernel wrote to the space, and ends the session.

The notebooks:

- [notebooks/sales_report.ipynb](notebooks/sales_report.ipynb) takes `region` and `months`, reads `data/sales.csv`, returns the totals as one value (`nbsandbox.output`), and writes `monthly.csv` as an artifact. Its input contract only allows the three regions in the data, so a wrong value is refused with `400 invalid_parameters` before anything runs.
- [notebooks/sales_by_month.ipynb](notebooks/sales_by_month.ipynb) takes the same input but streams its output: one item per month (`nbsandbox.emit`), half a second apart, as a chart would draw them. Its contract declares `{"mode": "stream", "item": …}`; the result's `output` is the list of the items.
- [notebooks/sales_dashboard.ipynb](notebooks/sales_dashboard.ipynb) draws charts with matplotlib from 26 weeks of a made-up chain of stores in Java (`data/orders.csv`, `data/stores.csv`): weekly revenue per province with 4-week averages, revenue by month and category (stacked), each store's revenue and growth, and each category's weekly units. Every chart is shown in the notebook (and `output.html`) and kept as a PNG artifact; the totals come back as JSON. Inputs: `provinces` (a subset of the six) and `weeks`.
- [notebooks/sales_map.ipynb](notebooks/sales_map.ipynb) draws a map of the same stores with matplotlib alone (runs have no network, so no map tiles): Java's provinces shaded by `metric` (`revenue`, `units` or `growth`), each store a bubble sized by revenue and coloured by growth, with labels, a scale bar and a north arrow. It keeps `map.png` and `provinces.geojson` (the provinces with their figures, for QGIS or any GIS tool) as artifacts.
- [notebooks/sales_deck.ipynb](notebooks/sales_deck.ipynb) builds the documents people ask for from `data/sales.csv`, as the run's artifacts: a PowerPoint deck with a chart per region (`sales.pptx`) and an Excel workbook of the monthly table (`sales.xlsx`), with the runner image's own libraries (python-pptx, openpyxl, matplotlib). Input: `title`. The web UI previews both on the run's page.
- [notebooks/charts.ipynb](notebooks/charts.ipynb) draws one interactive chart of `data/sales.csv` with Altair (Vega-Lite) and keeps it in three forms: `chart.html`, one page with the Vega libraries inlined, so it opens with no network (tooltips; click a region in the legend to pick it out); `chart.png`, drawn by vl-convert, for a deck or a PDF; and `chart.vl.json`, the chart's spec. Input: `title` ([docs/use/results.md](../docs/use/results.md#building-documents)).
- [reports/README.md](reports/README.md) is the tour's "quarterly reports" space README: a table, a task list and a Mermaid diagram, to show a Markdown file rendered in the web UI ([tour, step 25](../docs/start/tour.md#25-a-markdown-file-rendered)).

- [notebooks/github_api.ipynb](notebooks/github_api.ipynb) calls GitHub's public API from notebook code, through the run's fetcher ([docs/connect/http-apis.md](../docs/connect/http-apis.md)): a repository's stars and latest releases, for `repo`. It needs connections on, `api.github.com` allowed, and a space binding the name `github` to an `http` connection (see below); a GitHub token as the connection's secret raises the API's rate limit, and the notebook never sees it.

- [notebooks/compute_demo.ipynb](notebooks/compute_demo.ipynb) runs for about two minutes in three phases (memory growing to about 480 MiB, a busy CPU, 160 MiB written to the space and removed), so a run's usage charts and the web UI's **Compute** page have something to show. Start it in several spaces at once to see runs spread over the workers, and queue when they're all busy.

An image, for operators: [images/documents/](images/documents/Dockerfile) is a catalog image built `FROM` the runner image with LibreOffice and WeasyPrint, for turning decks, Word documents and HTML into PDFs (`make documents-image`; [docs/operate/images.md](../docs/operate/images.md#example-a-documents-image)).

The data: `sales.csv` is the small table the first two use; `orders.csv` and `stores.csv` are synthetic, written by [data/make_orders.py](notebooks/data/make_orders.py) (deterministic: run it again for the same files; the store locations are the real cities'); `java_provinces.geojson` is Java's six provinces from [Natural Earth](https://www.naturalearthdata.com/) (public domain), simplified to 13 KB.

## Running them

Against the development stack (`make up`), from the repository root:

```bash
export NBSANDBOX_URL=http://127.0.0.1:8080 NBSANDBOX_USER=alice NBSANDBOX_PASSWORD=alice-dev-password
```

```bash
python examples/python/run_notebook.py --region bandung --months 4
```

```bash
python examples/python/interactive_session.py
```

```bash
NBSANDBOX_MEMBER=bob NBSANDBOX_MEMBER_PASSWORD=bob-dev-password python examples/python/shared_space.py
# connections on, httpbin.org allowed (make up with NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED=httpbin.org):
NBSANDBOX_APP=bob NBSANDBOX_APP_PASSWORD=bob-dev-password python examples/python/for_your_users.py
```

```bash
go run ./examples/go/runnotebook -region surabaya
```

```bash
go run ./examples/go/runnotebook -stream
```

The chart and map notebooks need no client: `make seed` puts them in alice's **Sales analysis** space with their data and runs them once, so the web UI shows their charts and the map. Or run one by hand:

```bash
scripts/nbsandbox.sh runs start "$ID" sales_map.ipynb '{"metric": "growth"}'
```

```bash
go run ./examples/go/grpcclient -stream
```

The GitHub notebook needs connections on, with GitHub allowed (`NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED=api.github.com make up`), a connection, and a space that names it `github`:

```bash
A=alice:alice-dev-password U=http://127.0.0.1:8080
curl -su $A -H 'Content-Type: application/json' $U/v1/connections \
  -d '{"name": "github", "type": "http", "settings": {"url": "https://api.github.com/"}}'   # add "secret": {"value": "<token>"} for a higher rate limit
curl -su $A -X PUT -H 'Content-Type: application/json' $U/v1/spaces/$ID/connections \
  -d '{"default_environment": "main", "environments": {"main": {"github": "github"}}}'
curl -su $A -F file=@examples/notebooks/github_api.ipynb $U/v1/spaces/$ID/files
scripts/nbsandbox.sh runs start "$ID" github_api.ipynb '{"repo": "jupyter/notebook"}'
```

With tokens instead (see [docs/auth/overview.md](../docs/auth/overview.md)):

- `NBSANDBOX_TOKEN=<token issued for nbsandbox>`: used as is.
- Python only: `USER_TOKEN=<a signed-in user's token for your app>` plus `AZURE_TENANT_ID`, `APP_CLIENT_ID`, `APP_CLIENT_SECRET` and `NBSANDBOX_SCOPES` (e.g. `api://<nbsandbox client id>/nbsandbox.read api://<nbsandbox client id>/nbsandbox.runs`): the example exchanges the user's token for an nbsandbox token and caches it until shortly before it expires. nbsandbox then sees the user, so the space belongs to them.

The token needs the scopes for what the example does: `nbsandbox.spaces.write`, `nbsandbox.files.write`, `nbsandbox.runs` and `nbsandbox.read` (`nbsandbox.sessions` too for the interactive session), plus `nbsandbox.functions.publish` and `nbsandbox.functions.invoke` for the function part. A backend that only calls existing functions needs just `nbsandbox.functions.invoke nbsandbox.read`.

Each client run creates a new space: `example <date time>` (`run_notebook.py`, `go/runnotebook`, `go/grpcclient`), `interactive example <date time>` (`interactive_session.py`), `shared example <date time>` (`shared_space.py`) and `for <user> <time>` (`for_your_users.py`). The last two delete their own; delete the others in the web UI or with `DELETE /v1/spaces/{id}` when done.

## From an AI agent

The same API is available to AI agents (Claude Code, Claude Desktop, others) as MCP tools: `nbsandbox-mcp` lets an agent write a notebook into a space, run it and read the result, as its user, or open a notebook's interactive session and run cells in it one by one, its variables kept between calls (`open_session`, `run_cell`, `end_session`). With the development stack and the same variables as above:

```bash
claude mcp add nbsandbox -e NBSANDBOX_URL=http://127.0.0.1:8080 -e NBSANDBOX_USER=alice -e NBSANDBOX_PASSWORD=alice-dev-password -- go run ./cmd/nbsandbox-mcp
```

[docs/reference/mcp.md](../docs/reference/mcp.md) has the tools, other clients, and running it as a shared server.

