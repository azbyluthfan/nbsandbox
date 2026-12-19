[Docs](../README.md) › [Call it from code](../api/README.md) › Errors and retries

# Errors and retries

Which errors to retry, and how to retry safely. The examples use the `nb` helper from [Basics](http-api.md#basics).

| Status | `code` | What happened | What to do |
|---|---|---|---|
| `400` | `bad_request` | Malformed request: bad JSON, unknown field, bad path or ID; or a notebook that isn't Python. | Fix the request, or switch the notebook's kernel to Python 3. |
| `400` | `invalid_parameters` | Parameters aren't a valid object or break the notebook's input contract; `problems` lists JSON pointers. | Fix the parameters. |
| `400` | `invalid_contract` | The notebook's contract isn't a valid JSON Schema. | Fix the notebook's metadata. |
| `401` | `unauthorized` | Missing or wrong credentials, or an invalid or expired token. | Check the credentials; get a fresh token. |
| `403` | `forbidden` | The token lacks the endpoint's scope (named in `WWW-Authenticate`), or your role in a shared space is too low (the message names the role needed). | Request the scope at the identity provider, or the role from an owner of the space. |
| `404` | `not_found` | It doesn't exist, or you have no role in its space; or sessions or connections are turned off on this server (their routes answer `404`). | Check the IDs; ask the operator whether the feature is on. |
| `409` | `conflict` | A writing run or a read-write session is already active in the space; the run is (not) finished yet; the session has ended, or you have too many open; the target path exists; the folder isn't empty; a publish gave up waiting for the space's packages to build (`Retry-After: 30`); a function with queued or running calls can't be deleted; schedules are turned off (creating, changing, resuming, firing); resuming a schedule that isn't paused. | Wait (or retry after `Retry-After`), cancel, end a session, or pick another path; the message says which. |
| `412` / `428` | `version_mismatch` / `version_required` | A file save with a stale or missing version. | See [3](../use/spaces-and-files.md#edit-a-file-without-overwriting-someone-elses-changes). |
| `413` | `payload_too_large` | A file, the request, or the space's quota is too large; or a limit of how many is reached: spaces per owner, a function version's files, schedules per space or per creator (`schedules.max_per_space`, `max_per_creator`). Nothing was stored. | Make it smaller, free space, or delete one first. |
| `422` | `unprocessable` | `Idempotency-Key` reused with another body (a run or a space's creation), or missing packages with `dependency_check: reject` (`dependency_warnings` lists them). | Use a new key, or fix the imports. |
| `422` | `packages_failed` | The space's `requirements.txt` couldn't be built ([use/packages.md](../use/packages.md)); `build_log` says why. | Fix `requirements.txt`; a failed build is retried after a few minutes. |
| `429` | `too_many_requests` | Too many failed sign-ins for the username or address ([auth/limits.md](../auth/limits.md#failed-sign-ins)). | Wait for `Retry-After`. |
| `429` | `quota_exceeded` | A run limit is reached: the space's creator has `quotas.max_runs` runs queued or running, or you have `quotas.max_calls` function calls ([auth/limits.md](../auth/limits.md#quotas-per-owner)). Nothing was queued. | Retry after `Retry-After`, or when a run finishes. |
| `503` | `docker_unavailable` | Docker isn't reachable. | Retry after `Retry-After`. |
| `503` | `sessions_unavailable` | No worker can hold a session now: the workers are drained, or none runs sessions. | Retry after `Retry-After`. |
| `500` | `internal` | A bug. | Report it with the time and request. |

**A run that fails is not an HTTP error.** Submitting succeeded (`201`); the run's own outcome is in its `status` and its result's `error`. Retry a run only when `error.retryable` is true (`interrupted`, `platform_error`); any other failure will fail the same way with the same input. Send the same `Idempotency-Key` when retrying a request whose answer you didn't get, so you don't start the run twice.

---

The API guide: [The HTTP API](http-api.md) · [Spaces and files](../use/spaces-and-files.md) · [Runs](../use/runs.md) · [Schedules](../use/schedules.md) · [Sessions and connections](../use/sessions.md) · **Errors and retries** · [gRPC](grpc.md)
