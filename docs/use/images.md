[Docs](../README.md) › [Use](README.md) › Choosing an image

# Choosing an image

Every run and session runs in a **runner image**: Python 3.13 and a fixed set of packages. That image is called `default`. Your operator may offer more images, each built on the default one with what a team needs: system software (LibreOffice, a database client, GDAL), fonts, more Python packages. A space picks one by name, and its runs and sessions use it.

You never give an image reference yourself: only the names the operator lists.

For example, an image with LibreOffice and WeasyPrint lets a notebook turn a deck or a Word document into a PDF (`to-pdf report.pptx`) and HTML into a PDF; the default image builds the documents and charts themselves ([results.md](results.md#building-documents)). Operators: [an example documents image](../operate/images.md#example-a-documents-image).

## Which images there are

```bash
curl -s -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" "$NBSANDBOX_URL/v1/images"
curl -s -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" "$NBSANDBOX_URL/v1/runtime?image=documents"
```

- **`GET /v1/images`** lists them, `default` first: each with its `description`, its reference (`ref`, pinned by digest), whether you may use it (`usable`: some need a scope, named in `scope`), whether the workers have it ready (`status`, with the reason in `message` when not), its Python version and how many packages it has. gRPC `RunService.ListImages`; MCP `list_images`.
- **`GET /v1/runtime?image=<name>`** describes one image: every package with its version, the modules a notebook can import, the limits. Without `image` it describes `default`. An unknown name is `400`; an image the workers don't have ready yet is `503` (`image_unavailable`), with the reason.

## Setting a space's image

When creating the space, or later as an owner:

```bash
curl -s -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" -H 'Content-Type: application/json' \
  -d '{"name": "reports", "image": "documents"}' "$NBSANDBOX_URL/v1/spaces"
curl -s -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" -H 'Content-Type: application/json' -X PATCH \
  -d '{"image": "default"}' "$NBSANDBOX_URL/v1/spaces/$SPACE"
```

gRPC: `CreateSpaceRequest.image`, `UpdateSpaceRequest.image`; MCP: `create_space` takes `image`. Every view of a space carries its `image` (`default` when it has none).

**In the web UI**, when the operator offers more than one image, creating a space asks which, and the space's page shows its image; owners change it there. The editor's import check and completions follow the space's image.

- **A change applies to what starts afterwards.** Open sessions keep their image until they end; queued runs take the space's image when they start. A run never switches images half-way.
- **A run's result names its image:** `result.image` has its `name`, its `ref` (by digest) and its `id`.
- **The editor's completions** follow the image: `GET /v1/runtime/completions?image=<name>`.

## Functions and schedules

- **A published function version keeps its image:** publishing records the space's image name and its digest (`image` in the version's view, `{"name": "documents", "ref": "…@sha256:…"}`). Calls to that version run on that digest, even after the operator updates the image; publish again to take the new one. A version on `default` records no digest: its calls follow the runner image, as before.
- **A version whose image the operator removed** from the catalog is refused when called (`409`): publish it again from a space with another image.
- **Schedules follow their target:** a notebook schedule runs in the space's image at each fire; a function schedule in its version's. A fire refused for its image (removed, out of scope, `requirements.txt`) is recorded as refused; one whose image isn't ready yet waits, as when no worker can take runs.

## Refusals

| When | Answer |
|---|---|
| The name isn't in the catalog | `400`, naming it |
| The image needs a scope you don't have (the operator's choice) | `403`, naming the scope; also when setting it on a space |
| The operator removed the image from the catalog | `409` when a run or session starts, until an owner picks another; for a function version, until it is published again |
| The workers don't have the image ready yet (being pulled, or broken) | `503` `image_unavailable` with the reason and `Retry-After`; the other images keep working |
| The space has a `requirements.txt` at its top level and an image other than `default` | `400`, naming the file and the image |

## Packages

A space on an image other than `default` takes no `requirements.txt`: its packages come from its image. Remove the file (or rename it) to run there, or ask the operator for an image with the packages you need. [A space's own packages](packages.md) work as before on `default`.

The dependency check (`runs.dependency_check`) checks a notebook's imports against its space's image.

For operators: [operate/images.md](../operate/images.md).
