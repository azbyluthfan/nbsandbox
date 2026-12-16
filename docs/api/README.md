[Docs](../README.md) › Call it from code

# Call it from code

For services and scripts that call nbsandbox. The full reference, with every field and status code, is the OpenAPI spec: [api/openapi.yaml](../../api/openapi.yaml). Complete clients in Python and Go are in [examples/](../../examples/).

- [The HTTP API](overview.md): start here: authentication, IDs, errors, lists, the endpoint overview, viewing the spec, and the compatibility policy.
- [Spaces and files](spaces-and-files.md): setting up a space and its files, editing a file without overwriting someone else's changes, organising files, sharing.
- [Runs](runs.md): running a notebook and collecting its outputs, publishing and calling it, and which progress stream to use.
- [Schedules](schedules.md): creating, changing, pausing and firing schedules; their fires and the runs they started.
- [Sessions and connections](sessions-and-connections.md): opening a notebook's session and talking to its kernel; creating and binding connections.
- [Errors and retries](errors.md): every error code, which ones to retry, and retrying safely with an Idempotency-Key.
- [gRPC](grpc.md): the same operations over gRPC, gRPC-Web and Connect, and the services and their RPCs.
- [Publishing a function](functions.md): a notebook as a versioned function: writing the notebook, its input and output contract, publishing.
- [Calling a function](functions-call.md): invoking a function and reading its result, streamed output, status events, and the examples.
- [MCP for AI agents](mcp.md): nbsandbox-mcp: its tools, running it locally for one agent or shared for a team, and its scopes.
