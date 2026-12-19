[Docs](../README.md) › Use

# Using nbsandbox

For people who run notebooks on an nbsandbox server. The examples use `curl` and the small client `scripts/nbsandbox.sh`. The full API is in [../reference/http-api.md](../reference/http-api.md).

```bash
export NBSANDBOX_URL=https://nbsandbox.example.com NBSANDBOX_USER=alice NBSANDBOX_PASSWORD=...
```

The examples use basic auth, as on a development or small private server. Where nbsandbox signs people in with an identity provider, send `Authorization: Bearer <token>` instead of `-u` ([auth/overview.md](../auth/overview.md)). Another user's spaces never show up: they answer `404`, as if they didn't exist.

- [Spaces and files](spaces-and-files.md): creating a space and letting it expire; uploading, editing, moving and deleting its files.
- [Runs](runs.md): starting a run of a notebook or a Python script with parameters; what a run gets (limits, files, no network); its statuses; packages.
- [Results and live logs](results.md): a finished run's result, outputs and rendered notebook; building documents (decks, Word, Excel, PDF) as artifacts; following the log as it is written.
- [The web UI](web-ui.md): what the browser editor can do.
- [Schedules](schedules.md): running a notebook or calling a function at set times, as yourself: cron and time zones, what happens when a fire is skipped, waits or is refused, and pausing.
- [Interactive sessions](sessions.md): a notebook's live kernel, in the editor or through the API: read-write or read-only files, limits, usage.
- [Sharing a space](sharing.md): roles (read, write, owner), what sharing trusts, and each member reading data with their own connections.
- [A space's own packages](packages.md): adding Python packages with a requirements.txt, how the package set is built, and the operator's settings.
- [Choosing an image](images.md): the runner images a space can run in, setting a space's image, and what is refused.
- [Behind an agent app](agent-apps.md): one space per conversation, with an expiry, deleted when the conversation ends; what keeps a space alive; sizing.
