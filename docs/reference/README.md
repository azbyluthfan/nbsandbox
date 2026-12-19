[Docs](../README.md) › Reference

# Reference

Lookups: every interface nbsandbox offers, and its settings. How to use each for a task is under [use/](../use/README.md); the machine-readable definitions are the [OpenAPI spec](../../api/openapi.yaml) and the [gRPC definitions](../../api/proto/nbsandbox/v1/nbsandbox.proto). Complete clients in Python and Go are in [examples/](../../examples/).

- [The HTTP API](http-api.md): authentication, IDs, errors, lists, the endpoint overview, viewing the spec, and the compatibility policy.
- [gRPC](grpc.md): the same operations over gRPC, gRPC-Web and Connect, and the services and their RPCs.
- [MCP for AI agents](mcp.md): nbsandbox-mcp: its tools, running it locally for one agent or shared for a team, and its scopes.
- [The notebook library](notebook-library.md): every function of the `nbsandbox` Python module a notebook calls (results, reading, HTTP APIs, writing, errors), and the environment a run sees.
- [Errors and retries](errors.md): every error code, which ones to retry, and retrying safely with an Idempotency-Key.
- [Scopes](scopes.md): the scopes, and which endpoints each one allows.
- [Settings](settings.md): how configuration works (file, environment, Helm), and every section of the settings with the page that explains it.
