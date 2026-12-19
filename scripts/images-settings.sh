#!/bin/sh
# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0
#
# Prints config/settings.yaml with a local image in the catalog: the derived
# test image as "derived" (make test-images), or another one as NAME (make
# test-documents-image: "documents"), pinned by the digest Docker gave the
# local build. Docker's containerd image store (Docker Desktop's default, Docker
# Engine 29's) names a local build by its digest. With the classic store
# (Docker Engine 28, as on GitHub's runners) an image has none until it is
# pushed, so it is pushed to a throwaway registry on 127.0.0.1:5000 (the
# container nbsandbox-test-registry, removed by the make target) and pinned
# by that digest. IMAGES_SETTINGS_PUSH=1 does so on any store.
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
REGISTRY_IMAGE=registry:3@sha256:5899cc96578f6bebce9d7cf8a910ced5f15b42ca5914544d2552ba8e89cfb92a
REGISTRY=localhost:5000

# digest IMAGE PREFIX: the image's first repo@sha256 name starting with PREFIX.
digest() {
	docker image inspect "$1" --format '{{range .RepoDigests}}{{println .}}{{end}}' 2>/dev/null | grep "^$2" | head -n 1 || true
}

ref=$(digest "$image" "")
# IMAGES_SETTINGS_PUSH=1 takes the classic store's path on any store.
[ "${IMAGES_SETTINGS_PUSH:-}" = 1 ] && ref=""
case $ref in
*@sha256:*) ;;
*)
	docker inspect nbsandbox-test-registry >/dev/null 2>&1 ||
		docker run -d --name nbsandbox-test-registry -p 127.0.0.1:5000:5000 "$REGISTRY_IMAGE" >/dev/null
	docker start nbsandbox-test-registry >/dev/null
	local_ref="$REGISTRY/${image##*/}"
	case ${image##*/} in *:*) ;; *) local_ref="$local_ref:latest" ;; esac
	docker tag "$image" "$local_ref"
	i=0
	until docker push -q "$local_ref" >/dev/null 2>&1; do
		i=$((i + 1))
		if [ $i -ge 10 ]; then
			echo "images-settings: couldn't push $local_ref to the local registry" >&2
			exit 1
		fi
		sleep 1
	done
	ref=$(digest "$local_ref" "$REGISTRY/")
	case $ref in
	*@sha256:*) echo "images-settings: $image has no digest (Docker's classic image store): pushed it, as $ref" >&2 ;;
	*)
		echo "images-settings: $image has no digest, even pushed to $REGISTRY" >&2
		exit 1
		;;
	esac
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
