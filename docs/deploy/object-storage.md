[Docs](../README.md) › [Deploy](README.md) › Object storage

# Object storage

nbsandbox keeps file contents in an object store of its own: an S3-compatible bucket (AWS S3, RustFS, Ceph, MinIO and others) or an Azure Blob Storage container. This page is about that store and its credential. A user's own bucket, read by notebooks, is a connection instead: [Create a connection](../connect/create.md).

## What is stored there

- Spaces' files: notebooks, data, uploads.
- Runs' inputs and outputs: the notebook as it ran, its log, result, output notebook and artifacts.
- Published functions' bundles, and spaces' package sets.

PostgreSQL holds the index (which files exist, their versions and sizes); the object store holds the contents. Both are needed to restore a deployment ([Backups](../operate/backup.md)).

## Who uses the credential

**Only nbsandboxd.** It reads and writes the store for every API call, run and session. A run never gets the credential and has no network: nbsandboxd copies a run's files in before it starts and stores its outputs after it ends.

nbsandbox doesn't store the credential: it reads it from its environment at startup, or gets short-lived tokens from the cloud, and keeps it in memory. It is never written to the database or to the store, and never passed to a run, a fetcher or a package build.

## Choosing how nbsandboxd signs in

Best first:

1. **The cloud's identity, with no key** (AWS, Azure). nbsandboxd's service account or machine gets short-lived tokens from the cloud; there is nothing to store, leak or rotate.
2. **A Kubernetes Secret** (Helm, an S3-compatible store without cloud identity): the access key and secret key in a Secret you create and rotate, mapped into nbsandboxd's environment.
3. **Environment variables** (Docker Compose): the keys in `deploy/.env`, passed to nbsandboxd.

| Setting | Environment variable | |
|---|---|---|
| `storage.kind` | `NBSANDBOX_STORAGE` | `s3` or `azure` |
| `storage.s3.endpoint`, `bucket`, `region`, `prefix` | `NBSANDBOX_S3_ENDPOINT`, `_BUCKET`, `_REGION`, `_PREFIX` | where the objects are |
| `storage.s3.access_key` | `NBSANDBOX_S3_ACCESS_KEY` | empty with the secret key: the cloud's identity |
| `storage.s3.secret_key` | `NBSANDBOX_S3_SECRET_KEY` | set it in the environment, not in the settings file |
| `storage.azure.account_url`, `container`, `prefix` | `NBSANDBOX_AZURE_ACCOUNT_URL`, `_CONTAINER`, `_PREFIX` | with an identity |
| `storage.azure.connection_string` | `NBSANDBOX_AZURE_CONNECTION_STRING` | instead of `account_url`: an account key (Azurite, development) |

Every setting is in [config/settings.yaml](../../config/settings.yaml), and the Helm chart's in [values.yaml](../../deploy/helm/nbsandbox/values.yaml) (`storage:`).

## AWS S3 with IRSA or EKS Pod Identity

Leave the keys empty: nbsandboxd uses the AWS SDK's standard chain (web identity on Kubernetes, then the instance's role).

```yaml
# values.yaml
storage:
  kind: s3
  s3:
    endpoint: s3.eu-west-1.amazonaws.com
    region: eu-west-1
    bucket: my-nbsandbox
    tls: true
    existingSecret: ""     # no keys: the cloud's identity
serviceAccount:
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/nbsandbox   # IRSA
```

The role needs, on the bucket (or its prefix): `s3:GetObject`, `s3:PutObject`, `s3:DeleteObject`, `s3:ListBucket`, and `s3:CreateBucket` only with `createBucket: true`. Turn on versioning or replication for backups.

## Azure Blob Storage with Workload Identity (AKS)

```yaml
# values.yaml
storage:
  kind: azure
  azure:
    accountURL: https://mystorage.blob.core.windows.net
    container: nbsandbox
serviceAccount:
  annotations:
    azure.workload.identity/client-id: <the managed identity's client ID>
podLabels:
  azure.workload.identity/use: "true"
```

The managed identity needs **Storage Blob Data Contributor** on the storage account or the container, and a federated credential for nbsandbox's service account. The [AKS Terraform example](../../deploy/terraform/aks) creates all three. With `account_url`, nbsandboxd uses any identity Azure's default chain finds (workload identity, a VM's managed identity), so no storage key exists anywhere.

## An S3-compatible store with a Kubernetes Secret

For RustFS, Ceph, MinIO or another store without cloud identity:

```sh
kubectl -n nbsandbox create secret generic nbsandbox-storage \
  --from-literal=access-key=nbsandbox \
  --from-literal=secret-key="$(openssl rand -hex 24)"
```

```yaml
# values.yaml
storage:
  kind: s3
  s3:
    endpoint: objects.internal:9000
    bucket: nbsandbox
    tls: true
    existingSecret: nbsandbox-storage   # keys access-key and secret-key
```

The chart maps the two keys to `NBSANDBOX_S3_ACCESS_KEY` and `NBSANDBOX_S3_SECRET_KEY`; the key never appears in the values. Create the Secret with your usual tooling (External Secrets, Sealed Secrets, Vault). Give the key only the permissions listed for AWS above, on this bucket.

## Docker Compose

The Compose file bundles RustFS. `NBSANDBOX_S3_SECRET_KEY` in `deploy/.env` is both RustFS's key and nbsandboxd's ([One server with Docker](docker.md)). Keep `deploy/.env` readable by root only (`chmod 600`). To use your own S3 store or Azure container, remove the `rustfs` service and its `depends_on` entry under `nbsandboxd` in `deploy/docker-compose.yml`, and change the `NBSANDBOX_STORAGE` and `NBSANDBOX_S3_*` lines in nbsandboxd's `environment` there, or replace them with `NBSANDBOX_AZURE_*`. Those values override `settings.yaml`.

## Rotating a key

The cloud's identity needs none. For a key:

1. Create a second key for the same user in the store, with the same permissions.
2. Put it in the Secret (or `deploy/.env`) and restart nbsandboxd (`kubectl rollout restart` for both Deployments; `docker compose up -d nbsandboxd`). nbsandboxd reads the key only at startup.
3. When every process runs with the new key, delete the old one in the store.

With the bundled RustFS, its key and nbsandboxd's are the same variable, so both restart together.
