[Docs](../README.md) › Use

# Using nbsandbox

One page per task. Each says what the thing is, then how to do it **in the web UI** and **with the API**, so people and services find the task once. Every field and status code is in the [reference](../reference/README.md); the [tour](../start/tour.md) shows the web UI screen by screen.

The API examples use `curl` and the small client `scripts/nbsandbox.sh`:

```bash
export NBSANDBOX_URL=https://nbsandbox.example.com NBSANDBOX_USER=alice NBSANDBOX_PASSWORD=...
```

They use basic auth, as on a development or small private server. Where nbsandbox signs people in with an identity provider, send `Authorization: Bearer <token>` instead of `-u` ([auth/overview.md](../auth/overview.md)). Another user's spaces never show up: they answer `404`, as if they didn't exist.

- [Spaces and files](spaces-and-files.md): creating a space and letting it expire; uploading, editing without overwriting someone else's changes, moving and deleting files; changing a space.
- [Runs](runs.md): starting a run of a notebook or a Python script with parameters; what a run gets (limits, files, no network); its statuses; packages; following its progress.
- [Results and live logs](results.md): a finished run's result, outputs and rendered notebook; building documents (decks, Word, Excel, PDF) as artifacts; following the log as it is written.
- [Functions](functions.md): a notebook as a versioned function other services call: the notebook, its input and output contract, publishing, calling, streamed output, status events.
- [Interactive sessions](sessions.md): a notebook's live kernel: read-write or read-only files, connections, limits, usage, and talking to the kernel through the API.
- [Schedules](schedules.md): running a notebook or calling a function at set times, as yourself: cron and time zones, skipped and refused fires, pausing, firing now.
- [Sharing a space](sharing.md): roles (read, write, owner), groups, what sharing trusts, and each member reading data with their own connections.
- [A space's own packages](packages.md): adding Python packages with a requirements.txt, how the package set is built, and the operator's settings.
- [Choosing an image](images.md): the runner images a space can run in, setting a space's image, and what is refused.
- [Behind an agent app](agent-apps.md): one space per conversation, with an expiry, deleted when the conversation ends; what keeps a space alive; sizing.
- [The web UI](web-ui.md): what the browser editor can do, at a glance.
