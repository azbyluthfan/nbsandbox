[Docs](../README.md) › [Operate](README.md) › Images

# Images

Every run and session runs in the runner image (`docker.image`), called `default`. You can offer more: each built `FROM` the runner image with what a team needs, listed by name in the settings. A space picks one by name ([use/images.md](../use/images.md)); users never give an image reference.

The design and its reasons: [../design/images.md](../design/images.md).

## The catalog

```yaml
images:
  allowed_registries: [ghcr.io/acme/]       # every ref must start with one of these
  catalog:
    documents:
      ref: ghcr.io/acme/nbsandbox-documents@sha256:4f…   # pinned by digest
      description: LibreOffice and WeasyPrint, for PDFs from Office files and HTML
      scope: ""                             # optional: a scope a caller needs to use it
      trusted: false                        # true: may run under runc
```

nbsandboxd refuses to start when:
- a `ref` isn't pinned by digest (`repo@sha256:<64 hex>`): a tag alone could change what runs without the settings changing;
- a `ref` isn't in one of `allowed_registries`, each a registry or repository path: `ghcr.io/acme` allows `ghcr.io/acme/…` but not `ghcr.io/acme-tools/…`;
- a name isn't a run size's kind of name (`a-z`, `0-9`, `_`, `-`, starting with a letter), or is `default` (the runner image's);
- an image isn't `trusted` and runs have no sandbox ([below](#runtimes-and-trust)).

**A scope** works as a run size's ([capacity.md](capacity.md#run-sizes)): whoever sets the image on a space, starts a run or opens a session in a space using it needs it (`403` otherwise). Basic-auth users hold every scope.

**Updating an image** (a security rebuild) is a new digest in the settings and a restart, as for the runner image ([upgrade.md](upgrade.md#runner-image)). Runs started after the restart use it; runs never switch images half-way.

**Retiring an image** is removing it from the catalog. Spaces that name it are refused when a run or session starts (`409`, naming the image), until an owner picks another.

## Building an image

Start `FROM` the runner image of the release you run, pinned by digest, keep `/opt/nbsandbox/` and its Python, and end as user 1000:

```dockerfile
FROM ghcr.io/azbyluthfan/nbsandbox-runner:<release>@sha256:<digest>
USER root
RUN apt-get update && apt-get install -y --no-install-recommends libreoffice-writer-nogui && rm -rf /var/lib/apt/lists/*
USER 1000:1000
```

- **The runner image has no pip** (runs have no network). Install Python packages with the matching builder image (`nbsandbox-runner-builder`, the runner's packages plus pip) in a first stage and copy them into `/usr/local/lib/python3.13/site-packages/`, as [tests/images/derived/Dockerfile](../../tests/images/derived/Dockerfile) does, or install pip in your image first.
- **Don't change a package the runner has** to another version: the runner and its libraries were tested with theirs.
- **The contract:** the runner's manifest (`python /opt/nbsandbox/export_manifest.py`) says which contract the image speaks (`contract`) and which release it was built from (`runner_version`). nbsandboxd accepts this release's contract and the one before; an image built from an older runner isn't ready, with a message saying to rebuild it from this release's runner image. Rebuild your images when you upgrade nbsandbox across a contract change (the changelog says so).
- **Check it:** run [`nbsandbox-report check -image <name>`](../deploy/check-deployment.md) against the deployment once the image is in the catalog: the isolation, resource and failure checks in spaces using it.
- **Hardening doesn't depend on the image:** nbsandboxd sets the user (1000:1000), the command (`python /opt/nbsandbox/nbsandbox_runner.py`), the working directory, drops every capability, sets no-new-privileges and a read-only root file system, whatever the image's `USER`, `ENTRYPOINT` or file capabilities say. Its setuid binaries can't gain privileges.

## Example: a documents image

[examples/images/documents/](../../examples/images/documents/Dockerfile) is a complete image to copy: the runner image plus **LibreOffice** (Writer, Impress and Calc without their GUI), to turn PowerPoint, Word and Excel files into PDFs, and **WeasyPrint**, to render HTML and CSS to PDF. Both are system software pip can't install, too large for the default image. It is an example, not an image nbsandbox maintains: build it from the runner image of the release you run, push it to your registry, and patch it as you patch your other images.

```bash
docker build -t ghcr.io/acme/nbsandbox-documents:1 \
  --build-arg RUNNER=ghcr.io/azbyluthfan/nbsandbox-runner:<release>@sha256:<digest> \
  --build-arg BUILDER=ghcr.io/azbyluthfan/nbsandbox-runner-builder:<release>@sha256:<digest> \
  examples/images/documents
docker push ghcr.io/acme/nbsandbox-documents:1     # prints the digest for the catalog
```

```yaml
images:
  allowed_registries: [ghcr.io/acme/]
  catalog:
    documents:
      ref: ghcr.io/acme/nbsandbox-documents@sha256:<digest>
      description: LibreOffice and WeasyPrint, for PDFs from Office files and HTML
```

- **WeasyPrint** is installed in the builder image and only what it adds is copied in; the build fails if it would change a package the runner has.
- **LibreOffice needs a writable profile,** and a run's root file system is read-only. The image's `/usr/local/bin/to-pdf FILE [OUTDIR]` keeps it in `/tmp/lo-profile` (a run's `/tmp` is writable), converts the file and prints the PDF's path; it fails when LibreOffice made no PDF (`soffice` itself exits 0 then). The first conversion in a run creates the profile, about a second more.
- **Size:** LibreOffice is most of it. Built from this release's runner image it is 1.93 GB on disk, 670 MB more than the runner image (473 MB compressed, 177 MB more), and a worker stores only what it adds.
- **Check it** with `nbsandbox-report check -image documents` once it is in the catalog. In this repository, `make test-documents-image` builds it (`make documents-image`, tagged `nbsandbox-documents:dev`), puts it in the dev stack's catalog as `documents` and runs a notebook that converts a deck with LibreOffice and an HTML page with WeasyPrint.

In a notebook:

```python
import os, subprocess
from weasyprint import HTML

out = os.environ["NBSANDBOX_OUTPUT_DIR"]
pdf = subprocess.run(["to-pdf", "report.pptx", out], capture_output=True, text=True, check=True).stdout.strip()
HTML(string="<h1>Report</h1><p>Sales by region</p>").write_pdf(os.path.join(out, "page.pdf"))
```

## Runtimes and trust

A derived image adds software that runs next to the users' code, so it widens what a breakout could use.

- **An image other than `default` runs only in a sandbox by default:** gVisor on Docker (`docker.runtime: runsc`, [isolation/gvisor.md](../isolation/gvisor.md)), or a sandbox RuntimeClass on Kubernetes (`kubernetes.runtime_class`). Under runc without one, nbsandboxd refuses to start, naming the image.
- **`trusted: true`** vouches for an image you built or reviewed: it may run under runc too. nbsandboxd logs a warning for each trusted image under runc at startup.

## Getting images onto workers (Kubernetes)

- **The kubelet pulls each image by digest** when a Pod needs it. For a private registry, list the pull Secrets in the chart's `imagePullSecrets` (settings `kubernetes.image_pull_secrets`): run and session Pods, and the one-off Pods that read an image's manifest, carry them. Create each Secret in the runs namespace too: a Pod can only use Secrets of its own namespace. A Pod that can't pull fails with the kubelet's reason.
- **Each worker reads each image's manifest and completion index** in one-off Pods of that image (no network, the run Pod's restrictions and RuntimeClass), once per reference; a failure is retried after a minute, backing off to an hour. Until then the image isn't ready, as on Docker.
- **Helm:** `images.allowedRegistries` and `images.catalog` (written into the settings' `images`); an image that isn't `trusted` needs `runs.runtimeClass`.

## Getting images onto workers (Docker)

- **nbsandboxd pulls every catalog image by digest** at startup, in the background, through the Docker API. Pulls are anonymous: for a private registry, pull the image on the host yourself (`docker pull <ref>` after `docker login`) before or after starting nbsandboxd; it uses the local image once it is there. A failed pull is retried every minute, backing off to an hour.
- **Then it reads the image's manifest** by running `export_manifest.py` in a one-off container with no network (with the run hardening and runtime), checks its contract, and reads its completion index the same way. The `io.nbsandbox.manifest` label isn't used for these images: inherited from the runner image, it lists the runner's packages, not yours. The default image keeps using its label.
- **Until an image is ready,** runs and sessions in spaces using it get `503` (`image_unavailable`) with the reason and `Retry-After`; the other images keep working. `/readyz` reports the image's problem under `runner_image` without making the process unready (only the default image does that).
- **The socket proxy must allow pulls:** `POST /images/create`. The Compose files allow it; add it to your own proxy's rules.
- **In a cluster,** every worker pulls and reads every image; an API node answers from the workers' reports, and an image is ready when any worker that is up has it ready.

## Published functions

A function version keeps the image it was published with, by digest: calls run on that digest after you update the image ([use/images.md](../use/images.md#functions-and-schedules)). So workers keep those digests too: every minute each worker lists the digests that published versions use, for image names the catalog still has, and pulls and reads them as it does the catalog's. A digest goes out of use when no version uses it (versions are deleted with their function or space), or when you remove its name from the catalog, which refuses those versions (`409`) until they are published again. Versions on `default` follow the runner image.

## Disk

Every catalog image is on every worker, and so is every digest a published function version still uses. A derived image shares the runner image's layers, so it costs only what it adds (`docker image ls` on a worker, or your registry, shows the sizes; `GET /v1/images` lists the references), but each update is another copy for as long as versions published before it are kept: leave room for two of each, and prune images no longer in use (`docker image prune`; on Kubernetes the kubelet's image garbage collection). `docker image ls` shows the sizes; `GET /v1/runtime?image=<name>` names the reference.

## Packages

A space on an image other than `default` takes no `requirements.txt` (`400`, naming the file and the image): its packages come from its image. [Package sets](../use/packages.md) keep working on `default`.

---

Operating nbsandbox: [Monitoring](monitoring.md) · [The audit log](audit-log.md) · [Backup and restore](backup.md) · [Upgrading](upgrade.md) · [Capacity and run sizes](capacity.md) · **Images** · [Operating connections](connections.md) · [Operating sessions](sessions.md) · [Operating schedules](schedules.md) · [Runbooks](runbooks.md)
