# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
#
# The derived test image (make test-image): built FROM this checkout's runner
# image the way docs/operate/images.md says, with a Python package the
# runner doesn't have (humanize) and a small system tool (jq). make
# test-images and the weekly workflow run spaces in it.
ARG RUNNER=nbsandbox-runner:dev
ARG BUILDER=nbsandbox-runner-builder:dev

# Python packages: the runner image has no pip (runs have no network), so
# they are installed with the builder image (the runner's packages plus pip)
# into a folder that is copied in.
FROM ${BUILDER} AS packages
RUN pip install --no-cache-dir --no-deps --target /tmp/site humanize==4.12.3

FROM ${RUNNER}
USER root
RUN apt-get update && apt-get install -y --no-install-recommends jq && rm -rf /var/lib/apt/lists/* \
 && find / -xdev -type f -perm /6000 -exec chmod a-s {} +
COPY --from=packages /tmp/site/ /usr/local/lib/python3.13/site-packages/
# Changes what the second build's digest is, nothing else (make test-images
# publishes a function on one digest, then moves the catalog to another).
ARG EDITION=1
LABEL io.nbsandbox.test.edition=${EDITION}
USER 1000:1000
