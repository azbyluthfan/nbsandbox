[Docs](../README.md) › [Call it from code](../api/README.md) › gRPC

# gRPC

The same API is served over gRPC, gRPC-Web and the Connect protocol, on the same port as REST: [api/proto/nbsandbox/v1/nbsandbox.proto](../../api/proto/nbsandbox/v1/nbsandbox.proto). Seven services, one RPC per REST operation, with the same names as the scopes table uses:

| Service | RPCs |
|---|---|
| `SpaceService` | `CreateSpace`, `ListSpaces`, `GetSpace`, `UpdateSpace`, `DeleteSpace`, `UploadFiles` (client stream), `ListFiles`, `GetFile` (server stream), `PutFile` (client stream), `MoveFile`, `DeleteFile`, `CreateFolder`, `GetSpacePackages`, `BuildSpacePackages`, `ListMembers`, `PutMember`, `DeleteMember`, `TransferSpace` |
| `FunctionService` | `ListFunctions`, `GetFunction`, `DeleteFunction`, `PublishFunction`, `GetFunctionVersion`, `GetFunctionContract`, `InvokeFunction` (with `wait_seconds`), `InvokeFunctionStream` (server stream) |
| `AdminService` | `AdminListSpaces`, `AdminUpdateSpace`, `AdminDeleteSpace`, `AdminListRuns`, `AdminCancelRun`, `AdminGetDrain`, `AdminSetDrain`, `AdminListAudit`, `AdminListSessions`, `AdminEndSession`, `AdminPauseSchedule` |
| `ConnectionService` | `CreateConnection`, `ListConnections`, `GetConnection`, `UpdateConnection`, `DeleteConnection`, `ListDefinedConnections`, `GetSpaceConnections`, `SetSpaceConnections`, `GetSpaceNames`, `SetSpaceNames` |
| `ScheduleService` | `ListSchedules`, `CreateSchedule`, `GetSchedule`, `UpdateSchedule` (the fields set change), `DeleteSchedule`, `PauseSchedule`, `ResumeSchedule`, `FireSchedule`, `ListScheduleFires` |
| `SessionService` | `OpenSession`, `ListSessions`, `GetSession`, `EndSession`, `InterruptSession`, `RestartSession`, `SyncSession`, `GetSessionUsage`, `ReplaceSessionCredential`, `SessionChannel` (bidirectional stream: the WebSocket's messages; the first request names the session) |
| `RunService` | `GetRuntime`, `ListImages`, `GetCompletions`, `ListWorkers`, `CreateRun`, `ListRuns`, `GetRun`, `CancelRun`, `GetRunResult` (with `wait_seconds`), `FollowRunResult` (server stream: items, then the result), `DeleteRun`, `GetRunNotebook`, `GetRunHTML`, `GetRunLog`, `GetArtifact` (server streams), `ListArtifacts`, `PromoteArtifact`, `GetRunUsage`, `FollowRunLog`, `FollowRunEvents`, `FollowSpaceEvents` (server streams) |

- **Same data.** Every message has the fields of its REST JSON twin, with the same names. Parameters and outputs are `google.protobuf.Value`, times are `Timestamp`.
- **Same auth.** Send the same `authorization` metadata as the REST header (`Bearer <token>` or `Basic …`). Each RPC needs the same scope as its REST twin.
- **Errors map by meaning:**

  | gRPC code | REST status |
  |---|---|
  | `UNAUTHENTICATED` | 401 |
  | `PERMISSION_DENIED` | 403 |
  | `INVALID_ARGUMENT` | 400 |
  | `NOT_FOUND` | 404 |
  | `ALREADY_EXISTS` | 409, the path exists |
  | `FAILED_PRECONDITION` | other 409s, 412, 428, 422 (`packages_failed` included); a package set still building with `retry-after` |
  | `RESOURCE_EXHAUSTED` | 413; 429, with `retry-after` in the metadata |
  | `UNAVAILABLE` | 503, with `retry-after`; or the server is shutting down |
- **Optional fields.** `CreateSpaceRequest.expires_after` and `UpdateSpaceRequest`'s `name` and `expires_after` are `optional`: unset leaves the default or the current value. In `UpdateSpace`, `expires_after: "0"` (or `""`) removes the expiry, as REST's `null` does. `Space.expires_after` is `""` and `expires_at` unset when the space never expires ([spaces-and-files.md](../use/spaces-and-files.md#change-a-space)).
- **Waiting.** `GetRunResult` and `InvokeFunction` answer `RunOrResult`: the `result` once the run has finished, otherwise the `run` as it is now. `wait_seconds` (at most 60) waits for the result first.
- **Streams resume** like their SSE twins: `after` takes the last line number or event `seq` you received.
- **Plain gRPC needs HTTP/2.** nbsandboxd accepts it without TLS (h2c), for a proxy in front that terminates TLS. Caddy forwards it with `transport http { versions h2c }`.

Go clients can import the generated package `github.com/azbyluthfan/nbsandbox/gen/nbsandbox/v1/nbsandboxv1connect`; [examples/go/grpcclient](../../examples/go/grpcclient/main.go) runs a notebook with it. For other languages, generate from the `.proto` file. `make proto` regenerates the Go code.

---

The API guide: [The HTTP API](http-api.md) · [Spaces and files](../use/spaces-and-files.md) · [Runs](../use/runs.md) · [Schedules](../use/schedules.md) · [Sessions and connections](../use/sessions.md) · [Errors and retries](errors.md) · **gRPC**
