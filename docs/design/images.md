[Docs](../README.md) › [Design](README.md) › bring your own image

# Plan: bring your own image

**Status (2026-12-21):** built (B1 to B3) and released in v0.8.0. Where the build differs from the plan below:
- **Docker pulls are anonymous:** nbsandboxd pulls through the Docker API without registry credentials, so the host's `docker login` isn't used. For a private registry the operator pulls the image on each Docker host; nbsandboxd uses it once it is there.
- **Published versions' digests are pulled ahead, not on first use:** every minute each worker pulls and reads the digests that published function versions use (for image names still in the catalog), so an API node in a cluster never refuses a first call because no worker has the digest yet.
- **A version on `default` records no digest:** its calls follow the runner image, which a release updates, as before.
- **The default image's manifest still comes from its label on Docker**, and isn't contract-checked; a catalog image without `contract` (built from an older runner) isn't ready.
- **`/readyz` reports a catalog image's problem under `runner_image` without making the process unready:** only the runner image does that, so one broken image doesn't stop the others.
- **`requirements.txt` is also checked when a queued run or a session starts,** not only at submit: the file may appear in between.
- **`GET /v1/images` gives one status per image** (ready when a live worker has it ready, else the reason), not each worker's, and no sizes (the operator page points to `docker image ls`).
- **The weekly derived image runs in the Docker jobs** (runc; gVisor with the isolation suite in it), not yet in the Kubernetes jobs: loading a digest-pinned local image into kind isn't proven. Kubernetes is covered by unit tests of the Pods and the manifest reads.
- **The test image is pinned by the digest Docker's containerd image store gives a local build** (`repo@sha256:…`, no registry); with the classic store it would need a push to a registry first.

## Why

Every run, session and function call runs in the one runner image: Python 3.13 and a fixed set of packages. A space can add Python packages with a `requirements.txt` ([use/packages.md](../use/packages.md)), but not system software (LibreOffice, a database client, fonts, GDAL) or another language's kernel. Each such need would otherwise grow the default image, which every deployment pulls, patches and trusts.

With this plan, an operator offers more images: each is built `FROM` the runner image with what a team needs, and is listed by name in nbsandbox's settings. A space picks one by name; its runs, sessions and schedules use it. nbsandbox keeps the runner's contract stable across releases, so a team builds and patches its own image without forking nbsandbox.

## I1. The catalog

The operator lists the images in settings; users choose among them by name and never give an image reference.

```yaml
images:
  allowed_registries: [ghcr.io/acme/]       # every ref must start with one of these
  catalog:
    documents:
      ref: ghcr.io/acme/nbsandbox-documents@sha256:4f…   # pinned by digest
      description: LibreOffice and WeasyPrint, for PDFs from Office files and HTML
      scope: ""                             # optional: a scope a caller needs to use it
      trusted: false                        # see I3
```

- **The default image** is the runner image (`docker.image`, or the Helm value), named `default`. It is always in the catalog; a space without an image uses it.
- **Every `ref` is pinned by digest** (`repo@sha256:…`) and starts with an allowed registry; nbsandboxd refuses to start otherwise. A tag alone is refused: what runs must not change without the settings changing.
- **Names** follow the rules of run size names. `default` is reserved.
- **An image's scope**, if it has one, works as a run size's does ([operate/capacity.md](../operate/capacity.md#run-sizes)): the caller who starts a run, opens a session or calls a function needs it, and so does whoever sets it as a space's image.
- **Updating an image** (a security rebuild) is a new digest in the settings and a restart, as for the runner image today ([operate/upgrade.md](../operate/upgrade.md#runner-image)). Runs started after the restart use it; runs never switch images half-way.
- **Retiring an image** is removing it from the catalog. Spaces that name it get a refusal naming the image when a run or session starts (`409`), until an owner picks another.

## I2. Where an image is chosen

- **Per space:** a space has an `image` (a catalog name; empty means `default`). Its owners set it when they create the space or later; its runs, sessions and schedules use it. There is no image per run.
- **A change applies to what starts afterwards:** open sessions keep their image until they end; queued runs take the space's image when they start.
- **Function versions keep theirs:** publishing a function records the space's image name and its digest at that moment, as it records the package lock. Calls to that version run on that digest, even after the operator updates the image; republishing picks up the new one. A version whose image was retired from the catalog is refused with the reason (`409`).
- **Schedules** follow their target: a notebook schedule uses the space's image at each fire, a function schedule the version's.

## I3. Runtimes and trust

A derived image adds software that runs next to the user's code, so it widens what a breakout could use.

- **By default, a catalog image other than `default` runs only under gVisor** (`docker.runtime: runsc`) **or a sandbox RuntimeClass** on Kubernetes. With `runc` and no RuntimeClass, nbsandboxd refuses to start with such an image in the catalog, naming it.
- **`trusted: true`** lets the operator vouch for an image they built or reviewed: it may run under `runc` too. The settings check logs a warning for each trusted image under `runc`.
- **The hardening doesn't depend on the image:** nbsandboxd sets the user (1000:1000), the command and the working directory itself, drops every capability, sets no-new-privileges and a read-only root file system, whatever the image's `USER`, `ENTRYPOINT` or file capabilities say (on Docker, nbsandboxd now sets the entrypoint too, which it took from the image until now). The image's setuid binaries can't gain privileges.
- **Checked like the default image:** `nbsandbox-report check --image <name>` runs the isolation checks with a catalog image, and the weekly run checks a derived test image (I8).

## I4. The contract

- **An image is built `FROM` the runner image** of a supported release (`ghcr.io/azbyluthfan/nbsandbox-runner:<version>`), keeping `/opt/nbsandbox/` and the Python that runs it. It may add system packages, Python packages (in the image's own environment), fonts, and other kernels.
- **The manifest says which contract the image speaks:** `export_manifest.py` adds `contract` (an integer, raised only when the runner's interface to nbsandboxd changes incompatibly) and `runner_version` (the release the image was built from). nbsandboxd accepts the contracts it supports (this release's and the one before); otherwise the image isn't ready, with a message saying which runner release to rebuild from.
- **The manifest is read by running the image:** `python /opt/nbsandbox/export_manifest.py` in a one-off container with no network (a Pod on Kubernetes, as the default image's is read today), once per digest. The `io.nbsandbox.manifest` label isn't used for derived images: inherited from the base, it lists the base's packages, not the derived image's.
- **The completion index** for the editor comes from the image too (`export_completions.py`, once per digest, in the background), so `df.` and imports complete with the image's packages.
- **Not in the first version:** installing the runner into any Python image as a published package. It waits until someone needs an image that can't start `FROM` the runner image.

The docs give a Dockerfile to start from:

```dockerfile
FROM ghcr.io/azbyluthfan/nbsandbox-runner:<release>@sha256:<digest>
USER root
RUN apt-get update && apt-get install -y --no-install-recommends libreoffice-writer-nogui && rm -rf /var/lib/apt/lists/*
RUN pip install --no-cache-dir weasyprint
USER 1000:1000
```

## I5. Packages

- **A space with a catalog image other than `default` takes no `requirements.txt` in the first version:** its packages come from its image. A run or session in such a space with a `requirements.txt` at its top level is refused at submit (`400`), naming the file and the image.
- Package sets keep working as today on the default image. Building them against a derived image (the image as its own builder) is later work.
- The dependency check (`runs.dependency_check`) checks a notebook's imports against its space's image.

## I6. Getting images onto workers

- **Kubernetes:** the kubelet pulls each image by digest when a Pod needs it; private registries use the chart's `imagePullSecrets`, which the run and session Pods now carry. A Pod that can't pull fails with the kubelet's reason, as today.
- **Docker:** nbsandboxd pulls every catalog image by digest at startup and when the settings change, with the Docker daemon's registry credentials (`docker login` on the host), and the digests of published function versions on first use. Until an image is present, runs and sessions that need it are refused with `503` and the reason, and `/readyz` reports it under `runner_image`; the other images keep working.
- **Disk:** every image is on every worker. The capacity docs say so, with the sizes from `GET /v1/images`.

## I7. Interfaces

- **Settings and Helm:** `images.allowed_registries` and `images.catalog`, checked at startup (I1, I3).
- **`GET /v1/images`:** the catalog as the caller may use it: name, description, whether the caller has its scope, each worker's status for it, Python version and package count. `GET /v1/runtime?image=<name>` describes one image (today's response for the default image without the parameter).
- **Spaces:** `image` on create, update and read (REST, gRPC); refused if unknown or out of the caller's scope.
- **Function versions:** `image` (name and digest) on read.
- **MCP:** `create_space` takes `image`; a `list_images` tool lists the catalog.
- **Web UI:** an image picker in the space's settings and when creating a space; the runtime panel and completion follow the space's image.
- **Audit:** setting a space's image is a space update, recorded as today with the new image.
- **Runs:** a run's result names its image (name and digest), as it names the runner image today.

## I8. Tests

- **Unit:** the settings check (digest, registry, `default`, runtimes and `trusted`), the manifest's contract range, choosing the image for runs, sessions, schedules and function versions, refusals (unknown, retired, scope, `requirements.txt`).
- **Integration** (Docker, runc and gVisor; Kubernetes): a test image built `FROM` this checkout's runner image with an extra package and a system tool; a space using it imports the package and runs the tool; another space on `default` can't; a published function keeps its digest after the catalog entry changes; a session uses the space's image. The isolation suite runs once with the test image under gVisor.
- **Weekly:** the derived image in the Docker gVisor and Kubernetes jobs; `make test-images` locally.

## Build order

1. **B1:** settings and the catalog, the manifest read by running the image, per-image status and completions, the space's `image` through REST and gRPC, runs and sessions on Docker.
2. **B2:** Kubernetes (Pods with the image and `imagePullSecrets`), function versions keeping their digest, schedules.
3. **B3:** `GET /v1/images`, MCP, the web UI, `nbsandbox-report check --image`, docs (a user page and an operator page), the weekly jobs.

## Not in this plan

Images per run; images named by users rather than the operator; package sets on derived images; installing the runner into other images; notebooks in other languages (an R image built on this is the next step, [ROADMAP](../../ROADMAP.md)); the documents image itself (an example that waits for this).
