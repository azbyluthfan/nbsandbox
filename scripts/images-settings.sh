#!/bin/sh
# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
#
# Prints config/settings.yaml with a local image in the catalog: the derived
# test image as "derived" (make test-images), or another one as NAME (make
# test-documents-image: "documents"), pinned by the digest Docker gave the
# local build. Docker's containerd image store (Docker Desktop's default, Docker
# Engine 29's) names a local build by its digest; with the classic store
# the image has no digest until it is pushed to a registry.
#
#   scripts/images-settings.sh IMAGE [RUNTIME [NAME [DESCRIPTION]]]
#
# Under gVisor (RUNTIME runsc) the image isn't marked trusted; under runc it
# is (nbsandboxd refuses an untrusted image without a sandbox).
set -eu
image=$1
runtime=${2:-}
name=${3:-derived}
description=${4:-The derived test image (humanize, jq)}
ref=$(docker image inspect "$image" --format '{{index .RepoDigests 0}}' 2>/dev/null || true)
case $ref in
*@sha256:*) ;;
*)
	echo "images-settings: $image has no digest (Docker's classic image store?): push it to a registry and use its repo@sha256 reference" >&2
	exit 1
	;;
esac
trusted=true
[ "$runtime" = runsc ] && trusted=false
cat config/settings.yaml
cat <<YAML

images:
  allowed_registries: ["${ref%@*}"]
  catalog:
    $name:
      ref: $ref
      description: $description
      trusted: $trusted
YAML
