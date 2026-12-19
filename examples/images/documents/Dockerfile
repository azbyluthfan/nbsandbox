# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
#
# An example catalog image (make documents-image): the runner image plus
# LibreOffice, to turn PowerPoint, Word and Excel files into PDFs, and
# WeasyPrint, to render HTML and CSS to PDF. Both are system software pip
# can't install, too large for the default image. An example to copy, not
# an image nbsandbox maintains: build and patch your own
# (docs/operate/images.md#example-a-documents-image).
#
# Build it FROM the runner image of the release you run, pinned by digest:
#   docker build --build-arg RUNNER=ghcr.io/azbyluthfan/nbsandbox-runner:<release>@sha256:<digest> \
#     --build-arg BUILDER=ghcr.io/azbyluthfan/nbsandbox-runner-builder:<release>@sha256:<digest> .
ARG RUNNER=nbsandbox-runner:dev
ARG BUILDER=nbsandbox-runner-builder:dev
ARG WEASYPRINT=70.0

# Python packages: the runner image has no pip (runs have no network), so
# WeasyPrint is installed in the builder image (the runner's packages plus
# pip), refusing any change to a package the runner has, and only what it
# adds is copied in.
FROM ${BUILDER} AS packages
ARG WEASYPRINT
USER root
RUN pip freeze --all | sort > /tmp/before \
 && pip install --no-cache-dir --root-user-action=ignore "weasyprint==${WEASYPRINT}" \
 && pip freeze --all | sort > /tmp/after \
 && if comm -23 /tmp/before /tmp/after | grep .; then echo "WeasyPrint would change the runner's packages (above)" >&2; exit 1; fi \
 && comm -13 /tmp/before /tmp/after > /tmp/added && cat /tmp/added \
 && pip install --no-cache-dir --root-user-action=ignore --no-deps --target /tmp/site -r /tmp/added

FROM ${RUNNER}
USER root
# LibreOffice without its GUI: Writer, Impress and Calc (Word, PowerPoint
# and Excel files). Pango for WeasyPrint. Fonts: the runner's Noto fonts.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      libreoffice-writer-nogui libreoffice-impress-nogui libreoffice-calc-nogui \
      libpango-1.0-0 libpangoft2-1.0-0 libharfbuzz-subset0 \
 && rm -rf /var/lib/apt/lists/* \
 && find / -xdev -type f -perm /6000 -exec chmod a-s {} +
COPY --from=packages /tmp/site/ /usr/local/lib/python3.13/site-packages/
COPY to-pdf /usr/local/bin/to-pdf
RUN chmod 755 /usr/local/bin/to-pdf
USER 1000:1000
