# Using nbsandbox

For people who run notebooks on an nbsandbox server. The examples use `curl` and the small client `scripts/nbsandbox.sh`. The full API is in [api/overview.md](../api/overview.md).

```bash
export NBSANDBOX_URL=https://nbsandbox.example.com NBSANDBOX_USER=alice NBSANDBOX_PASSWORD=...
```

The examples use basic auth, as on a development or small private server. Where nbsandbox signs people in with an identity provider, send `Authorization: Bearer <token>` instead of `-u` ([auth/overview.md](../auth/overview.md)). Another user's spaces never show up: they answer `404`, as if they didn't exist.
