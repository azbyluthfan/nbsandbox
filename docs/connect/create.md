[Docs](../README.md) › [Connect data](README.md) › Create a connection

# Create a connection

A connection is yours: no one else can see or use it. Its secret is stored by nbsandbox's secret provider and never returned.

```sh
curl -u alice:… -X POST https://nbsandbox.example/v1/connections -H 'Content-Type: application/json' -d '{
  "name": "crm-prod",
  "type": "postgresql",
  "settings": {"host": "pg.internal", "database": "crm", "user": "nbsandbox_reader"},
  "secret": {"value": "…"}
}'
```

| Type | Settings | The secret |
|---|---|---|
| `postgresql` | `host`, `port` (5432), `database`, `user`, `tls` (`prefer`), `ca` | the password |
| `mysql` | `host`, `port` (3306), `database`, `user`, `tls` (`prefer`), `ca` | the password |
| `sqlserver` | `host`, `port` (1433), `database`, `user` (a SQL login), `tls` (`prefer`; not `verify`) | the password |
| `s3` | `endpoint` (`host[:port]`, no scheme), `bucket`, `region` (us-east-1), `access_key_id`, `use_ssl` (true), `url_style` (`vhost`, or `path` for MinIO, Ceph, RustFS), `ca` | the secret access key |
| `azureblob` | `account`, `container`, `endpoint` (a URL; `https://<account>.blob.core.windows.net`), `auth` (`connection_string`; or `account_key`, `sas`, `none`), `ca` | by `auth`: the connection string, the account key or the SAS token; none for `none` ([below](#azure-blob-storage)) |
| `http` | `url` (notebooks call paths under it), `auth` (`header`), and by `auth`: `auth_header` (Authorization) and `auth_prefix` (`"Bearer "`) for `header`; `user` for `basic`; `token_url`, `client_id`, `scope`, `audience` for `oauth2`; `credential` (`stored`, or `per_run`: each run, session or call sends its own, [per-run credentials](per-run-credentials.md)); `ca` | the token or API key (`header`, optional), the password (`basic`), the client secret (`oauth2`); none for `none` |

**Give nbsandbox a read-only user.** The database's own permissions are what really limits a query: nbsandbox refuses writes and more unless the connection is [writable](writes.md), but a role that can only `SELECT` the tables a notebook needs is the guarantee.

A connection may point only where the operator allows (`connections.allowed`); anything else is refused when you create it, and when a run starts.

**Encryption.** A database's `tls` says how nbsandbox talks to it:

| `tls` | |
|---|---|
| `off` | never encrypted |
| `prefer` (the default) | encrypted if the server offers it, but its certificate isn't checked |
| `require` | always encrypted, certificate not checked |
| `verify` | encrypted, and the certificate must come from a trusted authority and name the `host` you gave |

Only `verify` stops someone on the network between nbsandbox and the database from reading the data, or MySQL's password. Use it for any database you reach over a network you don't control. `verify` trusts the system's authorities (public ones), or, if you give `ca` (PEM certificates), those instead: your organisation's CA, or the bundle your cloud publishes for its databases. A refused certificate fails the run when it starts, with the driver's reason.

- MySQL with `verify` needs `host` to be a name, not an address.
- SQL Server connections can't be verified yet: DuckDB's SQL Server extension accepts any certificate. Use `require`, and reach SQL Server over a network you trust.
- Object storage with `use_ssl` (the default) always checks the certificate against the system's authorities. Give `ca` for a store with a private one (an internal MinIO).
- Azure Blob Storage is always https, certificate checked, unless the `endpoint` is an `http://` URL (an emulator). Give `ca` for a private authority.

## Azure Blob Storage

A connection reads one container of one storage account, as an `s3` connection reads one bucket:

```sh
curl -u alice:… -X POST https://nbsandbox.example/v1/connections -H 'Content-Type: application/json' -d '{
  "name": "lake-azure",
  "type": "azureblob",
  "settings": {"account": "contosodata", "container": "exports", "auth": "sas"},
  "secret": {"value": "sv=2022-11-02&ss=b&srt=co&sp=rl&se=…&sig=…"}
}'
```

- **`auth`** says what the secret is: `connection_string` (the default), `account_key`, `sas` (a SAS token, with or without the leading `?`), or `none` for a public container (no secret). Give the least you can: a SAS token for the one container, read and list only (`sp=rl`), expiring.
- **A connection string** gives its `AccountKey` or `SharedAccessSignature`; nbsandbox doesn't use its endpoints. Its `AccountName` must be `account`, and its `BlobEndpoint`, if it has one, must be the connection's `endpoint`.
- **`endpoint`** is Azure's by default, with the account in the host name. Set it for another cloud (`https://contosodata.blob.core.chinacloudapi.cn`), a private endpoint's name, or an emulator such as Azurite, which puts the account in the path: `http://azurite.internal:10000/devstoreaccount1`. Its path can only be the account.
- **The operator allows the account's host** (`connections.allowed`): `contosodata.blob.core.windows.net`, or `*.blob.core.windows.net` for any account.
- Other containers of the account are out of reach, even with a key that could read them: a query reads only `az://<container>/` (and the gateway, which sees only the account's host, lets the fetcher reach nothing else).

In a notebook it is like any object store: `lake.csv('exports/latest.csv')`, `lake.parquet('2026/*.parquet')`.

---

Connections: [Overview](overview.md) · **Create a connection** · [Use a connection](use.md) · [Call an HTTP API](http-apis.md) · [Write to a source](writes.md) · [Per-run credentials](per-run-credentials.md) · [Turning connections on](setup.md) · [Vault or OpenBao](vault.md)
