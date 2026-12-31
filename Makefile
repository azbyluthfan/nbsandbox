# Copyright 2026 The nbsandbox Authors
# SPDX-License-Identifier: Apache-2.0

GO       ?= go
VERSION  ?= dev
LDFLAGS  := -X main.version=$(VERSION)

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-16s %s\n", $$1, $$2}'

.PHONY: build
build: ## Build nbsandboxd into bin/
	$(GO) build -ldflags "$(LDFLAGS)" -o bin/nbsandboxd ./cmd/nbsandboxd

.PHONY: test
# A throwaway PostgreSQL for unit tests (data in tmpfs, gone when stopped).
# Each test gets its own schema (internal/store/storetest).
TEST_DB_NAME := nbsandbox-test-db
TEST_DB_URL  := postgres://nbsandbox:nbsandbox@127.0.0.1:55432/nbsandbox_test?sslmode=disable

.PHONY: test-db
test-db: ## Start the unit tests' PostgreSQL on 127.0.0.1:55432 (Docker needed)
	@if [ -z "$$(docker ps -q -f name=^$(TEST_DB_NAME)$$)" ]; then \
		docker container rm --force $(TEST_DB_NAME) >/dev/null 2>&1 || true; \
		docker run -d --name $(TEST_DB_NAME) -p 127.0.0.1:55432:5432 --tmpfs /var/lib/postgresql/data \
			-e POSTGRES_USER=nbsandbox -e POSTGRES_PASSWORD=nbsandbox -e POSTGRES_DB=nbsandbox_test \
			postgres:17-alpine@sha256:3540c0362c809df084ffac0ae69fe794515f9de92692f02178bcdce0ef0302ac -c max_connections=300 -c fsync=off >/dev/null; \
	fi
	@for i in $$(seq 1 60); do docker exec $(TEST_DB_NAME) pg_isready -q -U nbsandbox -d nbsandbox_test && exit 0; sleep 0.5; done; \
		echo "test database did not become ready"; exit 1

# The object storage adapters' shared test suite against real stores:
# RustFS (S3) and Azurite (Azure Blob Storage's emulator; its account key is
# Microsoft's published development key). Both throwaway, loopback only.
AZURITE_KEY := Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw==

.PHONY: test-blob
test-blob: ## Object storage adapters against RustFS and Azurite (Docker needed)
	@docker container rm --force nbsandbox-test-s3 nbsandbox-test-azurite >/dev/null 2>&1 || true
	@docker run -d --name nbsandbox-test-s3 -p 127.0.0.1:59000:9000 \
		-e RUSTFS_ACCESS_KEY=nbsandbox -e RUSTFS_SECRET_KEY=nbsandbox-test rustfs/rustfs:1.0.4@sha256:ed9210d6411d77ffceb70d94b964a3cb7d225983368bc25bebe01e995293dcc2 >/dev/null
	@docker run -d --name nbsandbox-test-azurite -p 127.0.0.1:59001:10000 \
		mcr.microsoft.com/azure-storage/azurite:3.35.0 azurite-blob --blobHost 0.0.0.0 --skipApiVersionCheck --loose >/dev/null
	@sleep 3
	NBSANDBOX_TEST_S3_ENDPOINT=127.0.0.1:59000 NBSANDBOX_TEST_S3_ACCESS_KEY=nbsandbox NBSANDBOX_TEST_S3_SECRET_KEY=nbsandbox-test \
	NBSANDBOX_TEST_AZURE_CONNECTION_STRING="DefaultEndpointsProtocol=http;AccountName=devstoreaccount1;AccountKey=$(AZURITE_KEY);BlobEndpoint=http://127.0.0.1:59001/devstoreaccount1;" \
		$(GO) test -count=1 -v -run 'PassesSuite' ./internal/blob/... ; status=$$?; \
		docker container rm --force nbsandbox-test-s3 nbsandbox-test-azurite >/dev/null 2>&1; exit $$status

# Object storage for ui-preview and run-native: a RustFS on 127.0.0.1:59010
# that keeps running (its data goes with the container).
DEV_S3_NAME := nbsandbox-dev-s3
DEV_S3_ENV  := NBSANDBOX_STORAGE=s3 NBSANDBOX_S3_ENDPOINT=127.0.0.1:59010 NBSANDBOX_S3_BUCKET=nbsandbox \
	NBSANDBOX_S3_ACCESS_KEY=nbsandbox NBSANDBOX_S3_SECRET_KEY=nbsandbox-dev-secret NBSANDBOX_S3_CREATE_BUCKET=true

.PHONY: dev-s3
dev-s3: ## Start a local RustFS (object storage) on 127.0.0.1:59010 for ui-preview and run-native
	@if [ -z "$$(docker ps -q -f name=^$(DEV_S3_NAME)$$)" ]; then \
		docker container rm --force $(DEV_S3_NAME) >/dev/null 2>&1 || true; \
		docker run -d --name $(DEV_S3_NAME) -p 127.0.0.1:59010:9000 \
			-e RUSTFS_ACCESS_KEY=nbsandbox -e RUSTFS_SECRET_KEY=nbsandbox-dev-secret rustfs/rustfs:1.0.4@sha256:ed9210d6411d77ffceb70d94b964a3cb7d225983368bc25bebe01e995293dcc2 >/dev/null; \
	fi
	@for i in $$(seq 1 60); do curl -s -o /dev/null http://127.0.0.1:59010/ && exit 0; sleep 0.5; done; \
		echo "object storage did not become ready"; exit 1

.PHONY: test-db-stop
test-db-stop: ## Stop the unit tests' PostgreSQL (its data is discarded)
	@docker container rm --force $(TEST_DB_NAME) >/dev/null 2>&1 || true

test: test-db ## Run unit tests (starts the test PostgreSQL)
	$(GO) test ./...

.PHONY: test-race
test-race: test-db ## Run unit tests with the race detector and coverage
	$(GO) test -race -coverprofile=coverage.out ./...

.PHONY: cover
cover: test-race ## Race-tested unit tests plus the coverage gate
	@scripts/coverage-gate.sh coverage.out

FUZZTIME ?= 30s

.PHONY: fuzz
fuzz: ## Run every fuzz target for FUZZTIME each (default 30s; the weekly CI run uses 3m)
	@set -e; for t in \
		spaces:FuzzValidatePath spaces:FuzzValidateNotebook runs:FuzzNormalizeParameters runs:FuzzParseRunEvent \
		deps:FuzzScanners isolation/docker:FuzzLineWriter auth:FuzzVerify auth:FuzzParseBasic \
		tarfs:FuzzReadTar contract:FuzzFromNotebook api:FuzzResumePoint blob:FuzzValidKey config:FuzzParseSize schedules:FuzzParseSpec; do \
		echo "== $${t#*:} (internal/$${t%%:*})"; \
		$(GO) test ./internal/$${t%%:*}/ -run '^$$' -fuzz "^$${t#*:}$$" -fuzztime $(FUZZTIME); \
	done

.PHONY: fmt
fmt: ## Format Go code
	$(GO) fmt ./...

.PHONY: vet
vet: ## Run go vet
	$(GO) vet ./...

.PHONY: lint
lint: ## Run golangci-lint (installed separately, see CONTRIBUTING.md)
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint not found: see CONTRIBUTING.md > Tools"; exit 1; }
	golangci-lint run ./...

.PHONY: vuln
vuln: ## Check dependencies for known vulnerabilities (govulncheck, installed separately)
	@command -v govulncheck >/dev/null 2>&1 || { echo "govulncheck not found: see CONTRIBUTING.md > Tools"; exit 1; }
	govulncheck ./...

.PHONY: headers
headers: ## Check licence headers on source files
	@scripts/check-license-headers.sh .

.PHONY: docs-check
docs-check: ## Check the docs: links and anchors resolve (docs/ paths named in code too), and every page is in the tree
	@python3 scripts/check-doc-links.py

.PHONY: check
check: headers docs-check vet lint cover ## Everything a PR must pass locally

.PHONY: tools
tools: ## Show which developer tools are installed
	@for t in go golangci-lint govulncheck docker; do \
		if command -v $$t >/dev/null 2>&1; then printf "  %-14s ok   (%s)\n" $$t "$$(command -v $$t)"; \
		else printf "  %-14s MISSING\n" $$t; fi; \
	done

RUNNER_IMAGE  ?= nbsandbox-runner:dev
BUILDER_IMAGE ?= nbsandbox-runner-builder:dev
NODE_IMAGE   ?= node:22.11.0-alpine3.20
PY_BASE      := python:3.13-slim@sha256:09a17cad02668ae61ece136b4fd36ac3849e14f670ebedb637ea3e15580525bc

# Docker's build cache grows with every image build (a few GB a day of
# rebuilds filled Docker Desktop's disk); after each build it is cut back to
# its most recent DOCKER_CACHE_MAX, so rebuilds stay fast; make docker-tidy
# clears it all (the soaks run it first). Only the build cache: no image,
# container or volume is touched.
DOCKER_CACHE_MAX ?= 4gb
TIDY_CACHE = -@docker builder prune -f --max-used-space $(DOCKER_CACHE_MAX) >/dev/null 2>&1 || true

.PHONY: docker-tidy
docker-tidy: ## Clear Docker's whole build cache (images stay; the next builds are slower) and show Docker's disk use
	-@docker builder prune -a -f 2>/dev/null | tail -1
	@docker system df

.PHONY: runner-image
runner-image: ## Build the runner image with its manifest label, and the builder image for package sets (Docker needed)
	docker build -q --target runner --build-arg VERSION=$(VERSION) -t $(RUNNER_IMAGE)-unlabelled runner-image >/dev/null
	@mkdir -p bin
	docker run --rm --network none --entrypoint python $(RUNNER_IMAGE)-unlabelled /opt/nbsandbox/export_manifest.py > bin/runner-manifest.json
	@# Second build is fully cached; it only adds the manifest label.
	docker build -q --target runner --build-arg VERSION=$(VERSION) --label "io.nbsandbox.manifest=$$(cat bin/runner-manifest.json)" -t $(RUNNER_IMAGE) runner-image >/dev/null
	@echo "built $(RUNNER_IMAGE) ($$(wc -c < bin/runner-manifest.json) byte manifest)"
	docker build -q --target builder -t $(BUILDER_IMAGE) runner-image >/dev/null
	@echo "built $(BUILDER_IMAGE) (builds spaces' package sets)"
	$(TIDY_CACHE)

.PHONY: runner-test
runner-test: ## Runner image tests and wrapper unit tests (Docker needed)
	@runner-image/tests/image_test.sh $(RUNNER_IMAGE)

.PHONY: runner-lock
runner-lock: ## Re-lock runner-image/requirements.txt with hashes (Docker needed)
	docker run --rm -v "$(CURDIR)/runner-image":/work -w /work $(PY_BASE) sh -c \
		'pip install -q --root-user-action=ignore pip-tools && pip-compile -q --generate-hashes --allow-unsafe --strip-extras --no-header --output-file requirements.txt requirements.in'

FETCHER_IMAGE ?= nbsandbox-fetcher:dev

.PHONY: fetcher-image
fetcher-image: ## Build the fetcher image: reads runs' external data (Docker needed)
	docker build -q -t $(FETCHER_IMAGE) fetcher-image >/dev/null
	@echo "built $(FETCHER_IMAGE)"
	$(TIDY_CACHE)

.PHONY: fetcher-test
fetcher-test: fetcher-image ## Fetcher gate and lockdown tests, inside the image (Docker needed)
	docker run --rm --network none --read-only --tmpfs /tmp -v "$(CURDIR)/fetcher-image/tests":/tests:ro \
		--entrypoint python $(FETCHER_IMAGE) -m unittest discover -s /tests -v

.PHONY: fetcher-lock
fetcher-lock: ## Re-lock fetcher-image/requirements.txt with hashes (Docker needed)
	docker run --rm -v "$(CURDIR)/fetcher-image":/work -w /work $(PY_BASE) sh -c \
		'pip install -q --root-user-action=ignore pip-tools && pip-compile -q --generate-hashes --allow-unsafe --strip-extras --no-header --output-file requirements.txt requirements.in'

.PHONY: workloads
workloads: ## Regenerate test workload notebooks (runner image needed)
	docker run --rm --user "$$(id -u):$$(id -g)" -v "$(CURDIR)/tests/workloads":/w -w /w --entrypoint python $(RUNNER_IMAGE) make_notebooks.py

# Local data directory (Docker Desktop shares /Users by default).
NBSANDBOX_DATA_DIR ?= $(HOME)/.local/share/nbsandbox
DESKTOP_SOCK     := unix://$(HOME)/.docker/run/docker.sock
COMPOSE          := NBSANDBOX_DATA_DIR=$(NBSANDBOX_DATA_DIR) docker compose -f deploy/docker-compose.dev.yml
export NBSANDBOX_DATA_DIR

.PHONY: dev-data
dev-data: ## Create the local data dir and install the demo users file
	@# A folder you can't write to was prepared for nbsandboxd's own user
	@# (on Linux: chown 1000:1000, as CI does after this target): use it as it is.
	@if [ -d "$(NBSANDBOX_DATA_DIR)" ] && [ ! -w "$(NBSANDBOX_DATA_DIR)" ]; then \
		echo "dev-data: $(NBSANDBOX_DATA_DIR) belongs to another user; using it as it is"; \
	else \
		mkdir -p "$(NBSANDBOX_DATA_DIR)/spaces" && chmod 700 "$(NBSANDBOX_DATA_DIR)" && \
		install -m 600 config/users.yaml "$(NBSANDBOX_DATA_DIR)/users.yaml"; \
	fi

.PHONY: up
up: dev-data ## Start the dev stack: API on 127.0.0.1:8080, web UI on 127.0.0.1:8090
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	$(COMPOSE) up -d --build
	$(TIDY_CACHE)

.PHONY: seed
seed: ## Fill the dev stack with example spaces, notebooks, data, runs and a function (as the demo users; safe to run again)
	$(GO) run ./scripts/seed

.PHONY: down
down: ## Stop the dev stack
	$(COMPOSE) down

# A small cluster (two API processes behind a load balancer, two workers)
# with its own data folder and volumes, on the same port as the dev stack.
CLUSTER_DATA_DIR ?= $(NBSANDBOX_DATA_DIR)-cluster
CLUSTER          := NBSANDBOX_DATA_DIR=$(CLUSTER_DATA_DIR) docker compose -f deploy/docker-compose.cluster.yml
CLUSTER_TEST_ENV := NBSANDBOX_CLUSTER=1 NBSANDBOX_COMPOSE=$(CURDIR)/deploy/docker-compose.cluster.yml \
	NBSANDBOX_DATA_DIR=$(CLUSTER_DATA_DIR) NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=60s

.PHONY: cluster-data cluster-up cluster-logs cluster-down wipe-cluster test-cluster test-cluster-failures
cluster-data:
	@mkdir -p "$(CLUSTER_DATA_DIR)/spaces" && chmod 700 "$(CLUSTER_DATA_DIR)"
	@install -m 600 config/users.yaml "$(CLUSTER_DATA_DIR)/users.yaml"

cluster-up: cluster-data ## Start the cluster stack (stops the dev stack): API on 127.0.0.1:8080
	$(COMPOSE) stop
	@$(STOP_KIND)
	$(CLUSTER) up -d --build

cluster-logs: ## Follow the cluster stack's logs
	$(CLUSTER) logs -f --tail=100

cluster-down: ## Stop the cluster stack
	$(CLUSTER) down

wipe-cluster: ## Stop the cluster stack and delete its volumes (the data folder is left to you)
	$(CLUSTER) down --volumes

test-cluster: cluster-data ## Integration tests through the cluster stack (Docker needed; stops the dev stack)
	$(COMPOSE) stop
	@$(STOP_KIND)
	$(CLUSTER_TEST_ENV) $(CLUSTER) up -d --build --force-recreate
	$(CLUSTER_TEST_ENV) $(GO) test -tags integration -count=1 -timeout 40m $(TESTFLAGS) ./tests/integration/

test-cluster-failures: cluster-data ## Only the cluster failure tests: kill workers, API nodes, Postgres (stops the dev stack)
	$(COMPOSE) stop
	@$(STOP_KIND)
	$(CLUSTER_TEST_ENV) $(CLUSTER) up -d --build --force-recreate
	$(CLUSTER_TEST_ENV) $(GO) test -tags integration -count=1 -timeout 20m -run '^TestCluster' $(TESTFLAGS) ./tests/integration/

# A Kubernetes cluster in Docker (kind), with the chart installed: API on
# 127.0.0.1:8080, two API processes, two workers starting runs as Pods.
# kind and helm run through go run; kubectl is the one inside the kind node.
KIND        := $(GO) run sigs.k8s.io/kind@v0.33.0
HELM        := $(GO) run helm.sh/helm/v3/cmd/helm@v3.17.3
KIND_DIR    := deploy/kubernetes/kind
# The local cluster's network plugin: cilium (default) or calico, which both
# enforce NetworkPolicy, or kindnet (kind's own), which doesn't fully: with
# it the workers must refuse to run notebooks (make test-k8s-cni-refuses).
# Each plugin gets its own cluster; one runs at a time (they share :8080).
K8S_CNI     ?= cilium
# Run Pods' RuntimeClass: "" (the node's default, runc) or gvisor, which
# installs gVisor in the kind node first (scripts/kind-gvisor.sh).
K8S_RUNTIME_CLASS ?=
# The node's pids limit per Pod. With runc it is the run's process limit.
# With gVisor it also counts gVisor's own threads, so it is only a backstop
# (4 x 256 + 256); the run's limit is RLIMIT_NPROC inside the sandbox.
KIND_POD_PIDS := $(if $(filter gvisor,$(K8S_RUNTIME_CLASS)),1280,300)
# Each run's memory on kind. Run Pods reserve all of it: with Docker under
# 4 GB, two runs at once (the isolation test's holder and probe) don't fit
# at 1GiB; K8S_RUN_MEMORY=512MiB does.
K8S_RUN_MEMORY ?= 1GiB
# The Kubernetes version: the newest supported (default) or the oldest
# (docs/deploy/kubernetes.md#supported-versions). Node images pinned by digest.
K8S_VERSION ?= 1.37
KIND_IMAGE_1.37 := kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5
KIND_IMAGE_1.34 := kindest/node:v1.34.11@sha256:44e222ee2132dab25ff87301682f89eb82c7880ea3a1bf543bfe9708fd08d67d
KIND_IMAGE  := $(or $(KIND_IMAGE_$(K8S_VERSION)),$(error K8S_VERSION must be 1.37 or 1.34))
KIND_NAME   := nbsandbox$(if $(filter cilium,$(K8S_CNI)),,-$(K8S_CNI))$(if $(filter 1.37,$(K8S_VERSION)),,-k8s$(subst .,,$(K8S_VERSION)))
KIND_NODE   := $(KIND_NAME)-control-plane
KIND_CONFIG := $(CURDIR)/bin/kind-kubeconfig-$(K8S_CNI)
KUBECTL     := docker exec -i $(KIND_NODE) kubectl --kubeconfig=/etc/kubernetes/admin.conf
CILIUM_VERSION := 1.20.4
CALICO_VERSION := 3.29.3
METRICS_SERVER_VERSION := 0.8.0
# Every local kind cluster publishes 127.0.0.1:8080 like the Compose stacks:
# those stop them (they keep their state; make k8s-up starts one again).
STOP_KIND := scripts/stop-kind.sh

K8S_TEST_ENV := NBSANDBOX_CLUSTER=1 NBSANDBOX_K8S=1 NBSANDBOX_KIND_NODE=$(KIND_NODE) NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=150s \
	NBSANDBOX_TEST_CONNECTIONS=1

.PHONY: k8s-images k8s-cluster k8s-up k8s-logs k8s-down test-k8s test-k8s-conformance test-k8s-cni-refuses
k8s-images: runner-image fetcher-image
	docker build -q -f deploy/nbsandboxd.Dockerfile -t nbsandboxd:dev . >/dev/null

# The cluster and its network plugin, with the images, PostgreSQL and RustFS.
k8s-cluster: k8s-images
	-$(COMPOSE) stop
	-$(CLUSTER) stop
	@$(STOP_KIND)
	@mkdir -p bin
	-docker start $(KIND_NODE) >/dev/null 2>&1
	@sed 's/^name: nbsandbox$$/name: $(KIND_NAME)/; $(if $(filter kindnet,$(K8S_CNI)),s/disableDefaultCNI: true/disableDefaultCNI: false/,)' \
		$(KIND_DIR)/kind.yaml > bin/kind-$(K8S_CNI).yaml
	$(KIND) get clusters 2>/dev/null | grep -qx $(KIND_NAME) || $(KIND) create cluster --config bin/kind-$(K8S_CNI).yaml --image $(KIND_IMAGE)
	$(KIND) export kubeconfig --name $(KIND_NAME) --kubeconfig $(KIND_CONFIG)
	@# A node that was stopped needs a moment before its API server answers.
	@for i in $$(seq 90); do $(KUBECTL) get --raw /readyz >/dev/null 2>&1 && exit 0; sleep 2; done; echo "API server not ready" >&2; exit 1
ifeq ($(K8S_CNI),cilium)
	$(HELM) upgrade --install cilium cilium --repo https://helm.cilium.io --version $(CILIUM_VERSION) -n kube-system \
		--kubeconfig $(KIND_CONFIG) --set image.pullPolicy=IfNotPresent --set ipam.mode=kubernetes --wait --timeout 10m
else ifeq ($(K8S_CNI),calico)
	$(KUBECTL) apply --server-side --force-conflicts -f https://raw.githubusercontent.com/projectcalico/calico/v$(CALICO_VERSION)/manifests/calico.yaml >/dev/null
	@# kind's nodes are containers: Felix must not insist on strict reverse-path filtering.
	$(KUBECTL) -n kube-system set env daemonset/calico-node FELIX_IGNORELOOSERPF=true
	@# Its 250m CPU request would leave kind's 4-CPU node short of two runs (1.25 CPU each); Cilium's agent requests none.
	$(KUBECTL) -n kube-system set resources daemonset/calico-node -c calico-node --requests=cpu=0
	$(KUBECTL) -n kube-system rollout status daemonset/calico-node --timeout=10m
else ifneq ($(K8S_CNI),kindnet)
	$(error K8S_CNI must be cilium, calico or kindnet)
endif
	$(KUBECTL) wait --for=condition=Ready nodes --all --timeout=300s
	@# metrics-server, for the compute view's samples (docs/design/compute-view.md). kind's
	@# kubelets have self-signed certificates.
	$(KUBECTL) apply --server-side --force-conflicts -f https://github.com/kubernetes-sigs/metrics-server/releases/download/v$(METRICS_SERVER_VERSION)/components.yaml >/dev/null
	@$(KUBECTL) -n kube-system get deploy metrics-server -o jsonpath='{.spec.template.spec.containers[0].args}' | grep -q kubelet-insecure-tls || \
		$(KUBECTL) -n kube-system patch deployment metrics-server --type=json -p '[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'
	@# Free the space of images no Pod uses (earlier loads' copies; Docker Desktop's disk fills up),
	@# before loading this build's: the runner's and fetcher's are only used once a run starts.
	-@docker exec $(KIND_NODE) crictl rmi --prune >/dev/null 2>&1
	$(KIND) load docker-image nbsandboxd:dev nbsandbox-runner:dev nbsandbox-runner-builder:dev nbsandbox-fetcher:dev --name $(KIND_NAME)
	$(KUBECTL) apply -f - < $(KIND_DIR)/deps.yaml
	$(KUBECTL) -n nbsandbox delete secret nbsandbox-users --ignore-not-found
	$(KUBECTL) -n nbsandbox create secret generic nbsandbox-users --from-file=users.yaml=/dev/stdin < config/users.yaml
	$(KUBECTL) -n nbsandbox rollout status deploy/postgres deploy/rustfs --timeout=300s
	@docker exec $(KIND_NODE) sh -c 'grep -qx "podPidsLimit: $(KIND_POD_PIDS)" /var/lib/kubelet/config.yaml || \
		{ sed -i "s/^podPidsLimit: .*/podPidsLimit: $(KIND_POD_PIDS)/" /var/lib/kubelet/config.yaml && systemctl restart kubelet && echo "podPidsLimit $(KIND_POD_PIDS)"; }'
ifeq ($(K8S_RUNTIME_CLASS),gvisor)
	scripts/kind-gvisor.sh $(KIND_NODE)
else ifneq ($(K8S_RUNTIME_CLASS),)
	$(error K8S_RUNTIME_CLASS must be empty or gvisor)
endif

k8s-up: k8s-cluster ## Start nbsandbox on a local Kubernetes (kind, in Docker; K8S_CNI=cilium|calico, K8S_RUNTIME_CLASS=gvisor): API on 127.0.0.1:8080
	$(HELM) upgrade --install nbsandbox deploy/helm/nbsandbox -n nbsandbox -f $(KIND_DIR)/values.yaml \
		--set runs.runtimeClass=$(K8S_RUNTIME_CLASS) --set runs.memory=$(K8S_RUN_MEMORY) --kubeconfig $(KIND_CONFIG) --wait --timeout 5m
	$(KUBECTL) -n nbsandbox rollout restart deploy/nbsandbox-api deploy/nbsandbox-worker
	$(KUBECTL) -n nbsandbox rollout status deploy/nbsandbox-api deploy/nbsandbox-worker --timeout=180s

k8s-logs: ## Follow the local Kubernetes stack's logs
	$(KUBECTL) -n nbsandbox logs -f -l app.kubernetes.io/instance=nbsandbox --prefix --max-log-requests 10 --tail=100

k8s-down: ## Delete the local Kubernetes cluster (K8S_CNI picks which)
	$(KIND) delete cluster --name $(KIND_NAME)

# The connection tests' sources (containers), and the names connections may
# point to: theirs, and a second name for the TLS ones that their
# certificates don't carry (deploy/kubernetes/kind/values.yaml lists them too).
TEST_SOURCES := nbsandbox-src-pg nbsandbox-src-s3 nbsandbox-src-azure nbsandbox-src-mysql nbsandbox-src-mssql \
	nbsandbox-src-tls-pg nbsandbox-src-tls-mysql nbsandbox-src-tls-s3 nbsandbox-src-api nbsandbox-src-keycloak
comma := ,
TEST_SOURCES_ALLOWED := $(subst $(eval) ,$(comma),$(strip $(TEST_SOURCES) nbsandbox-src-tls-pg-alias nbsandbox-src-tls-mysql-alias))

test-k8s-conformance: k8s-up ## The backend conformance suite against the local Kubernetes cluster
	NBSANDBOX_TEST_KUBECONFIG=$(KIND_CONFIG) $(GO) test -count=1 -timeout 20m -run Conformance $(TESTFLAGS) ./internal/isolation/kubernetes/

test-k8s: k8s-up ## Integration tests through the local Kubernetes stack (K8S_CNI=cilium|calico)
	$(K8S_TEST_ENV) $(GO) test -tags integration -count=1 -timeout 40m $(TESTFLAGS) ./tests/integration/; \
		status=$$?; docker rm -fv $(TEST_SOURCES) >/dev/null 2>&1; exit $$status

.PHONY: test-k8s-packages
test-k8s-packages: k8s-up ## A space's own packages on the local Kubernetes stack: builds through the gateway to PyPI, sets copied into Pods
	$(K8S_TEST_ENV) NBSANDBOX_TEST_PACKAGES=1 $(GO) test -tags integration -count=1 -timeout 30m -run 'TestPackages' $(TESTFLAGS) ./tests/integration/

# The Helm upgrade test: the newest release's chart and published image on
# kind, then this checkout's chart upgrading it in place (docs/project/releasing.md).
.PHONY: test-helm-upgrade
test-helm-upgrade: k8s-cluster ## Helm upgrade from UPGRADE_FROM's chart to this checkout's, on kind; checks the data survives (resets the kind stack's database)
	KIND_NODE=$(KIND_NODE) KIND_CONFIG=$(KIND_CONFIG) KIND_DIR=$(CURDIR)/$(KIND_DIR) \
		HELM="$(HELM)" GO=$(GO) FROM=$(UPGRADE_FROM) TESTFLAGS="$(TESTFLAGS)" \
		RUN_MEMORY=512MiB RUN_CPUS=0.5 HELM_SET="--set runs.runtimeClass=$(K8S_RUNTIME_CLASS) --set runs.memory=512MiB --set runs.cpus=0.5" scripts/helm-upgrade-test.sh

# Connections with their secrets in Vault: OpenBao (development mode) in the
# kind cluster, configured as an operator would, and the connection tests
# against it (referenced secrets too). The stack goes back to the kubernetes
# provider afterwards.
VAULT_VALUES := --set connections.secretsProvider=vault --set connections.vault.address=http://openbao.vault.svc:8200 \
	--set 'connections.vault.references={teams}'
.PHONY: test-k8s-vault
test-k8s-vault: k8s-up ## Connections with secrets in Vault (OpenBao in the local Kubernetes stack)
	$(KUBECTL) apply -f - < $(KIND_DIR)/openbao.yaml
	$(KUBECTL) -n vault rollout status deploy/openbao --timeout=180s
	$(KIND_DIR)/openbao-setup.sh "$(KUBECTL)"
	$(HELM) upgrade --install nbsandbox deploy/helm/nbsandbox -n nbsandbox -f $(KIND_DIR)/values.yaml $(VAULT_VALUES) \
		--set runs.runtimeClass=$(K8S_RUNTIME_CLASS) --set runs.memory=$(K8S_RUN_MEMORY) --kubeconfig $(KIND_CONFIG) --wait --timeout 5m
	$(KUBECTL) -n nbsandbox rollout restart deploy/nbsandbox-api deploy/nbsandbox-worker
	$(KUBECTL) -n nbsandbox rollout status deploy/nbsandbox-api deploy/nbsandbox-worker --timeout=180s
	$(K8S_TEST_ENV) NBSANDBOX_TEST_VAULT=1 $(GO) test -tags integration -count=1 -timeout 30m -run 'TestConnections' $(TESTFLAGS) ./tests/integration/; \
		status=$$?; docker rm -fv $(TEST_SOURCES) >/dev/null 2>&1; \
		$(HELM) upgrade --install nbsandbox deploy/helm/nbsandbox -n nbsandbox -f $(KIND_DIR)/values.yaml --kubeconfig $(KIND_CONFIG) >/dev/null; exit $$status

# kind's own network plugin (kindnet) doesn't enforce the deny-all policy
# (run Pods reach the API server, kubelet, workers, internet): the workers must notice and refuse runs.
test-k8s-cni-refuses: ## On kindnet, workers find the network open and refuse runs
	$(MAKE) k8s-cluster K8S_CNI=kindnet
	$(HELM) upgrade --install nbsandbox deploy/helm/nbsandbox -n nbsandbox -f $(KIND_DIR)/values.yaml \
		--kubeconfig $(CURDIR)/bin/kind-kubeconfig-kindnet --timeout 5m
	docker exec nbsandbox-kindnet-control-plane kubectl --kubeconfig=/etc/kubernetes/admin.conf -n nbsandbox \
		rollout status deploy/nbsandbox-api --timeout=300s
	NBSANDBOX_CLUSTER=1 NBSANDBOX_K8S=1 NBSANDBOX_KIND_NODE=nbsandbox-kindnet-control-plane NBSANDBOX_EXPECT_OPEN_NETWORK=1 \
		$(GO) test -tags integration -count=1 -timeout 15m -v -run '^TestNetworkNotEnforcedRefusesRuns$$' ./tests/integration/

.PHONY: soak-cluster soak-k8s
soak-cluster: cluster-data ## The soak on the cluster stack (two API processes, two workers), each process judged on its own
	$(COMPOSE) stop
	@$(STOP_KIND)
	$(CLUSTER_TEST_ENV) $(SOAK_ENV) NBSANDBOX_RUN_CONCURRENCY=2 $(CLUSTER) up -d --build --force-recreate
	$(CLUSTER_TEST_ENV) $(SOAK_ENV) SOAK_DURATION=$(SOAK_DURATION) REPORT_DIR="$(CURDIR)/bin/soak-cluster" $(GO) test -tags integration -count=1 -timeout 13h -parallel 8 -v -run '^TestSoak$$' ./tests/integration/

soak-k8s: k8s-up ## The soak on the local Kubernetes stack, cleanup timers shortened
	$(HELM) upgrade nbsandbox deploy/helm/nbsandbox -n nbsandbox -f $(KIND_DIR)/values.yaml -f $(KIND_DIR)/soak.yaml \
		--kubeconfig $(KIND_CONFIG) --wait --timeout 5m
	$(KUBECTL) -n nbsandbox rollout status deploy/nbsandbox-api deploy/nbsandbox-worker --timeout=180s
	$(K8S_TEST_ENV) NBSANDBOX_RUN_RETENTION=10m NBSANDBOX_EVENT_RETENTION=10m NBSANDBOX_IDEMPOTENCY_WINDOW=10m NBSANDBOX_CLEANUP_EVERY=2m \
		SOAK_DURATION=$(SOAK_DURATION) REPORT_DIR="$(CURDIR)/bin/soak-k8s" $(GO) test -tags integration -count=1 -timeout 13h -parallel 8 -v -run '^TestSoak$$' ./tests/integration/
	$(HELM) upgrade nbsandbox deploy/helm/nbsandbox -n nbsandbox -f $(KIND_DIR)/values.yaml --kubeconfig $(KIND_CONFIG) --wait --timeout 5m

.PHONY: report-k8s
report-k8s: k8s-up ## Run the integration suite on the local Kubernetes stack and write docs/isolation/isolation-report-kubernetes.md (K8S_RUNTIME_CLASS=gvisor adds gVisor beside runc)
	rm -rf bin/findings-k8s/$(or $(K8S_RUNTIME_CLASS),runc)
	$(K8S_TEST_ENV) REPORT_DIR="$(CURDIR)/bin/findings-k8s" $(GO) test -tags integration -count=1 -timeout 60m -v ./tests/integration/
	$(GO) run ./cmd/nbsandbox-report -in bin/findings-k8s -out docs/isolation/isolation-report-kubernetes.md -require

.PHONY: proto
proto: ## Regenerate the gRPC Go code from api/proto (buf through go run; nothing to install)
	cd api/proto && $(GO) run github.com/bufbuild/buf/cmd/buf@v1.55.1 lint
	cd api/proto && $(GO) run github.com/bufbuild/buf/cmd/buf@v1.55.1 generate

.PHONY: wipe-dev
wipe-dev: ## Stop the dev stack and delete its database and object store volumes (asks first; YES=1 to skip)
	@if [ "$(YES)" != 1 ]; then \
		printf 'This deletes every space, file and run of the dev stack (its database and object store). Type "wipe" to go on: '; \
		read answer; [ "$$answer" = wipe ] || { echo "Nothing deleted."; exit 1; }; \
	fi
	$(COMPOSE) down --volumes
	@echo "dev database removed; delete $(NBSANDBOX_DATA_DIR) yourself for a completely fresh start"

.PHONY: logs
logs: ## Follow the dev stack's logs
	$(COMPOSE) logs -f

.PHONY: run-native
run-native: build dev-data test-db dev-s3 ## Run nbsandboxd on this machine against Docker Desktop (no proxy; database: the test PostgreSQL)
	NBSANDBOX_DATABASE_URL="$(TEST_DB_URL)&search_path=native" $(DEV_S3_ENV) NBSANDBOX_S3_PREFIX=native/ \
	NBSANDBOX_USERS_FILE="$(NBSANDBOX_DATA_DIR)/users.yaml" NBSANDBOX_LISTEN=127.0.0.1:8080 \
	NBSANDBOX_UI_ENABLED=true NBSANDBOX_UI_LISTEN=127.0.0.1:8090 \
	NBSANDBOX_DOCKER_HOST="$${NBSANDBOX_DOCKER_HOST:-$(DESKTOP_SOCK)}" \
	./bin/nbsandboxd -config config/settings.yaml

UI_PREVIEW_DATA ?= $(HOME)/.local/share/nbsandbox-ui-preview

.PHONY: ui-preview
ui-preview: build test-db dev-s3 ## Work on the web UI: nbsandboxd on 127.0.0.1:18080, UI on :18090, own data folder and schema; runs can't start
	@mkdir -p "$(UI_PREVIEW_DATA)" && chmod 700 "$(UI_PREVIEW_DATA)"
	@install -m 600 config/users.yaml "$(UI_PREVIEW_DATA)/users.yaml"
	NBSANDBOX_DATA_DIR="$(UI_PREVIEW_DATA)" NBSANDBOX_USERS_FILE="$(UI_PREVIEW_DATA)/users.yaml" \
	NBSANDBOX_DATABASE_URL="$(TEST_DB_URL)&search_path=ui_preview" $(DEV_S3_ENV) NBSANDBOX_S3_PREFIX=ui-preview/ \
	NBSANDBOX_LISTEN=127.0.0.1:18080 NBSANDBOX_UI_ENABLED=true NBSANDBOX_UI_LISTEN=127.0.0.1:18090 \
	NBSANDBOX_DOCKER_HOST=unix:///nonexistent/nbsandbox-ui-preview.sock \
	NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED='*.internal' \
	NBSANDBOX_CONNECTIONS_MASTER_KEY=ZGV2LW9ubHktbWFzdGVyLWtleS0wMTIzNDU2Nzg5YWI= \
	NBSANDBOX_GATEWAY_KEY=ZGV2LW9ubHktZ2F0ZXdheS1rZXktMDEyMzQ1Njc4OWE= \
	./bin/nbsandboxd -config config/settings.yaml

# Docker Desktop's socket, when present (Go programs ignore docker contexts).
BACKEND_DOCKER_HOST ?= $(shell test -S "$(HOME)/.docker/run/docker.sock" && echo "unix://$(HOME)/.docker/run/docker.sock")

.PHONY: test-backend
test-backend: ## Backend conformance suite against the local Docker daemon
	NBSANDBOX_DOCKER_HOST="$(BACKEND_DOCKER_HOST)" $(GO) test -tags integration -count=1 -timeout 15m $(TESTFLAGS) ./internal/isolation/...

.PHONY: test-integration
# The soak: several spaces at once, sampled every minute, judged on trends;
# cleanup timers shortened so every cleanup path runs many times. 45 min by
# default (the weekly CI run); SOAK_DURATION=12h before a release. docs/perf/soak-tests.md has the
# baseline it is compared with.
SOAK_DURATION ?= 45m
SOAK_ENV := NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=60s NBSANDBOX_RUN_CONCURRENCY=4 NBSANDBOX_SESSIONS_PER_USER=0 \
	NBSANDBOX_RUN_RETENTION=10m NBSANDBOX_EVENT_RETENTION=10m NBSANDBOX_IDEMPOTENCY_WINDOW=10m NBSANDBOX_CLEANUP_EVERY=2m \
	NBSANDBOX_SCHEDULES_MIN_INTERVAL=1m

.PHONY: soak
# -parallel 8: every soak worker at once. Go's default is the number of CPUs,
# and on a 4-CPU runner one of the five workers never ran.
soak: dev-data docker-tidy ## Soak test (default 45m): leaks judged on trends, cleanup timers shortened (restarts the stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	$(SOAK_ENV) $(COMPOSE) up -d --build --force-recreate nbsandboxd
	$(SOAK_ENV) SOAK_DURATION=$(SOAK_DURATION) $(GO) test -tags integration -count=1 -timeout 13h -parallel 8 -v -run '^TestSoak$$' ./tests/integration/

# Reading under load: a fetcher's cost per run, a burst of reading runs,
# and throughput through the gateway (numbers for docs/perf/fetchers.md).
.PHONY: load-connections
load-connections: ## Reading runs under load: per-run cost, a burst, gateway throughput (LOAD_RUNS, default 16)
	NBSANDBOX_LOAD=1 NBSANDBOX_RUN_CONCURRENCY=$(or $(LOAD_CONCURRENCY),4) $(MAKE) test-connections TESTFLAGS="-v -run TestConnectionsLoad"

# The soak with reading beside it: connections on, the test sources up, and
# a space that reads runs, refused runs, function calls and sessions in turn.
.PHONY: soak-connections
soak-connections: dev-data fetcher-image docker-tidy ## Soak test with reading runs, sessions and function calls (connections on; default 45m)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	$(SOAK_ENV) NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED=$(TEST_SOURCES_ALLOWED) \
		$(COMPOSE) up -d --build --force-recreate nbsandboxd gateway
	mkdir -p bin/soak-connections
	$(SOAK_ENV) NBSANDBOX_TEST_CONNECTIONS=1 SOAK_DURATION=$(SOAK_DURATION) REPORT_DIR="$(CURDIR)/bin/soak-connections" \
		$(GO) test -tags integration -count=1 -timeout 13h -parallel 8 -v -run '^TestSoak$$' ./tests/integration/; \
		status=$$?; docker rm -fv $(TEST_SOURCES) >/dev/null 2>&1; exit $$status

test-integration: dev-data ## Integration tests against the dev stack (Docker needed; restarts the stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=60s NBSANDBOX_SESSIONS_PER_USER=0 $(COMPOSE) up -d --build
	NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=60s $(GO) test -tags integration -count=1 -timeout 30m $(TESTFLAGS) ./tests/integration/

# Schedules end to end: every minute allowed (schedules.min_interval 1m) and
# a 2 s poll, so a fire comes within seconds of its minute; a run time limit
# over the slow run's 100 s. Slow (each test waits for minute boundaries):
# about 15 minutes. The stack goes back to its defaults afterwards.
SCHEDULES_ENV := NBSANDBOX_SCHEDULES_MIN_INTERVAL=1m NBSANDBOX_SCHEDULES_POLL=2s NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=150s NBSANDBOX_AUTH_GROUPS_MAX_AGE=30s

.PHONY: test-schedules test-cluster-schedules
test-schedules: dev-data ## Scheduled runs end to end against the dev stack (about 15 minutes; restarts the stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	$(SCHEDULES_ENV) NBSANDBOX_SESSIONS_PER_USER=0 $(COMPOSE) up -d --build --force-recreate nbsandboxd
	$(SCHEDULES_ENV) NBSANDBOX_TEST_SCHEDULES=1 $(GO) test -tags integration -count=1 -timeout 40m -run '^TestSchedules' $(TESTFLAGS) ./tests/integration/; \
		status=$$?; $(COMPOSE) up -d --force-recreate nbsandboxd; exit $$status

# The same through the cluster stack: two API processes fire the schedules,
# and each fire time must still have exactly one fire.
test-cluster-schedules: cluster-data ## Scheduled runs through the cluster stack: two API nodes, one fire each time (stops the dev stack)
	$(COMPOSE) stop
	@$(STOP_KIND)
	$(CLUSTER_TEST_ENV) $(SCHEDULES_ENV) $(CLUSTER) up -d --build --force-recreate
	$(CLUSTER_TEST_ENV) $(SCHEDULES_ENV) NBSANDBOX_TEST_SCHEDULES=1 $(GO) test -tags integration -count=1 -timeout 40m \
		-run '^TestSchedules' $(TESTFLAGS) ./tests/integration/

# Expiring spaces end to end: expiries of seconds (a test-only knob) and a
# cleanup every 10 s (its shortest). About 2 minutes. The stack goes back to
# its defaults afterwards.
EXPIRY_ENV := NBSANDBOX_SPACES_MIN_EXPIRY=5s NBSANDBOX_CLEANUP_EVERY=10s NBSANDBOX_SHUTDOWN_GRACE=5s

.PHONY: test-expiry
test-expiry: dev-data ## Expiring spaces end to end against the dev stack (about 2 minutes; restarts the stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	$(EXPIRY_ENV) NBSANDBOX_SESSIONS_PER_USER=0 $(COMPOSE) up -d --build --force-recreate nbsandboxd
	$(EXPIRY_ENV) NBSANDBOX_TEST_EXPIRY=1 $(GO) test -tags integration -count=1 -timeout 10m -run '^TestSpaceExpiry$$' $(TESTFLAGS) ./tests/integration/; \
		status=$$?; $(COMPOSE) up -d --force-recreate nbsandboxd; exit $$status

TEST_IMAGE ?= nbsandbox-test-derived:dev
# Which tests make test-images runs; the weekly gVisor job adds
# TestIsolationSuite, the isolation checks in the derived image.
IMAGES_TESTS ?= ^TestImages

.PHONY: test-image
test-image: ## Build the derived test image FROM the runner image (tests/images/derived: humanize and jq), and its second edition (Docker needed)
	docker build -q --build-arg RUNNER=$(RUNNER_IMAGE) --build-arg BUILDER=$(BUILDER_IMAGE) -t $(TEST_IMAGE) tests/images/derived >/dev/null
	@echo "built $(TEST_IMAGE) ($$(docker image inspect $(TEST_IMAGE) --format '{{.Id}}'))"
	docker build -q --build-arg RUNNER=$(RUNNER_IMAGE) --build-arg BUILDER=$(BUILDER_IMAGE) --build-arg EDITION=2 -t $(TEST_IMAGE)2 tests/images/derived >/dev/null
	@echo "built $(TEST_IMAGE)2 ($$(docker image inspect $(TEST_IMAGE)2 --format '{{.Id}}'): the same, another digest)"

DOCUMENTS_IMAGE ?= nbsandbox-documents:dev

.PHONY: documents-image
documents-image: ## Build the example documents image FROM the runner image (examples/images/documents: LibreOffice, WeasyPrint; Docker needed)
	docker build -q --build-arg RUNNER=$(RUNNER_IMAGE) --build-arg BUILDER=$(BUILDER_IMAGE) -t $(DOCUMENTS_IMAGE) examples/images/documents >/dev/null
	@echo "built $(DOCUMENTS_IMAGE) ($$(docker image inspect $(DOCUMENTS_IMAGE) --format '{{index .RepoDigests 0}}'))"
	$(TIDY_CACHE)

.PHONY: test-documents-image
test-documents-image: dev-data runner-image documents-image ## The example documents image end to end: the dev stack with it in its catalog as "documents" (restarts the stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	@mkdir -p bin/test-images
	scripts/images-settings.sh $(DOCUMENTS_IMAGE) "$(NBSANDBOX_DOCKER_RUNTIME)" documents "LibreOffice and WeasyPrint, for PDFs from Office files and HTML" > bin/test-images/settings-documents.yaml
	NBSANDBOX_SETTINGS=$(CURDIR)/bin/test-images/settings-documents.yaml NBSANDBOX_SESSIONS_PER_USER=0 $(COMPOSE) up -d --build --force-recreate nbsandboxd
	NBSANDBOX_TEST_DOCUMENTS_IMAGE=1 $(GO) test -tags integration -count=1 -timeout 15m -run '^TestDocumentsImage' $(TESTFLAGS) ./tests/integration/; \
		status=$$?; NBSANDBOX_SETTINGS= $(COMPOSE) up -d --force-recreate nbsandboxd; \
		docker container rm -f -v nbsandbox-test-registry >/dev/null 2>&1; exit $$status

.PHONY: test-images
test-images: dev-data runner-image test-image ## Bring your own image end to end: the dev stack with the derived test image in its catalog (restarts the stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	@mkdir -p bin/test-images
	scripts/images-settings.sh $(TEST_IMAGE) "$(NBSANDBOX_DOCKER_RUNTIME)" > bin/test-images/settings.yaml
	scripts/images-settings.sh $(TEST_IMAGE)2 "$(NBSANDBOX_DOCKER_RUNTIME)" > bin/test-images/settings-2.yaml
	NBSANDBOX_SETTINGS=$(CURDIR)/bin/test-images/settings.yaml NBSANDBOX_SESSIONS_PER_USER=0 $(COMPOSE) up -d --build --force-recreate nbsandboxd
	NBSANDBOX_SETTINGS=$(CURDIR)/bin/test-images/settings.yaml NBSANDBOX_TEST_IMAGES_NEXT=$(CURDIR)/bin/test-images/settings-2.yaml \
		NBSANDBOX_SESSIONS_PER_USER=0 NBSANDBOX_TEST_IMAGES=1 NBSANDBOX_CHECK_IMAGE=derived \
		$(GO) test -tags integration -count=1 -timeout 30m -run '$(IMAGES_TESTS)' $(TESTFLAGS) ./tests/integration/; \
		status=$$?; NBSANDBOX_SETTINGS= $(COMPOSE) up -d --force-recreate nbsandboxd; \
		docker container rm -f -v nbsandbox-test-registry >/dev/null 2>&1; exit $$status

.PHONY: test-connections
test-connections: dev-data fetcher-image ## Reading external data, end to end: the dev stack with connections on, sources on the gateway's network
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED=$(TEST_SOURCES_ALLOWED) NBSANDBOX_CONNECTIONS_WRITES_MAX_BYTES=1MiB \
		NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=120s NBSANDBOX_SESSIONS_PER_USER=0 $(COMPOSE) up -d --build
	NBSANDBOX_TEST_CONNECTIONS=1 NBSANDBOX_CONNECTIONS_WRITES_MAX_BYTES=1MiB NBSANDBOX_RUN_TIMEOUT=120s $(GO) test -tags integration -count=1 -timeout 20m -run 'TestConnections' $(TESTFLAGS) ./tests/integration/; \
		status=$$?; docker rm -fv $(TEST_SOURCES) >/dev/null 2>&1; exit $$status

.PHONY: perf-fetcher-http
perf-fetcher-http: dev-data fetcher-image runner-image ## A fetcher for HTTP APIs only: its memory and TLS throughput at 0.25, 0.5 and 1 CPU (docs/perf/fetchers.md; restarts the dev stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	@mkdir -p bin/perf-fetcher-http
	@set -e; for cpus in 0.25 0.5 1; do \
		f=bin/perf-fetcher-http/settings-$$cpus.yaml; \
		sed -e "s/^  fetcher_http_cpus: .*/  fetcher_http_cpus: $$cpus/" -e "s/^  fetcher_http_memory: .*/  fetcher_http_memory: 1GiB/" \
			config/settings.yaml > $$f; \
		NBSANDBOX_SETTINGS=$(CURDIR)/$$f NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED=$(TEST_SOURCES_ALLOWED) \
			NBSANDBOX_RUN_TIMEOUT=300s $(COMPOSE) up -d --build --force-recreate nbsandboxd >/dev/null 2>&1; \
		echo "== fetcher_http_cpus $$cpus"; \
		NBSANDBOX_TEST_CONNECTIONS=1 NBSANDBOX_TEST_FETCHER_PERF=1 $(GO) test -tags integration -count=1 -timeout 10m -v \
			-run '^TestFetcherHTTPOnlyPerf$$' ./tests/integration/ | grep -E 'FETCHER_HTTP_PERF|FAIL|ok' || true; \
	done; docker rm -fv $(TEST_SOURCES) >/dev/null 2>&1; \
	NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED=$(TEST_SOURCES_ALLOWED) $(COMPOSE) up -d --force-recreate nbsandboxd >/dev/null

.PHONY: perf-fetcher-sql
perf-fetcher-sql: dev-data fetcher-image runner-image ## A fetcher that serves SQL: its peak memory and query times at fetcher_memory 1GiB, 512MiB, 384MiB and 256MiB (docs/perf/fetchers.md; restarts the dev stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	@mkdir -p bin/perf-fetcher-sql
	@set -e; for mem in 1GiB 512MiB 384MiB 256MiB; do \
		f=bin/perf-fetcher-sql/settings-$$mem.yaml; \
		sed -e "s/^  fetcher_memory: [^ ]*/  fetcher_memory: $$mem/" config/settings.yaml > $$f; \
		NBSANDBOX_SETTINGS=$(CURDIR)/$$f NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED=$(TEST_SOURCES_ALLOWED) \
			NBSANDBOX_RUN_TIMEOUT=600s $(COMPOSE) up -d --build --force-recreate nbsandboxd gateway >/dev/null 2>&1; \
		echo "== fetcher_memory $$mem"; \
		NBSANDBOX_TEST_CONNECTIONS=1 NBSANDBOX_TEST_SQLSERVER=0 NBSANDBOX_TEST_FETCHER_PERF=1 $(GO) test -tags integration -count=1 -timeout 30m -v \
			-run '^TestFetcherSQLPerf$$' ./tests/integration/ | grep -E 'FETCHER_SQL_PERF|FAIL|ok' || true; \
	done; docker rm -fv $(TEST_SOURCES) >/dev/null 2>&1; \
	NBSANDBOX_CONNECTIONS_ENABLED=true NBSANDBOX_CONNECTIONS_ALLOWED=$(TEST_SOURCES_ALLOWED) $(COMPOSE) up -d --force-recreate nbsandboxd >/dev/null

# The release the upgrade test starts from: the newest one (docs/project/releasing.md).
UPGRADE_FROM ?= v0.8.1

.PHONY: test-upgrade
test-upgrade: fetcher-image ## Upgrade from UPGRADE_FROM (the newest release, its published image) on the same volumes; checks the data survives (stops the dev stack, keeps its data)
	FROM=$(UPGRADE_FROM) GO=$(GO) TESTFLAGS="$(TESTFLAGS)" scripts/upgrade-test.sh

.PHONY: test-worker-memory
test-worker-memory: dev-data runner-image ## A Docker worker starts runs by their sizes' memory (runs.worker_memory; restarts the dev stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	@mkdir -p bin/test-worker-memory
	@sed -e 's/^  sizes: {}/  sizes: {small: {memory: 512MiB}, large: {memory: 1536MiB}}/' -e 's/^  default_size: ""/  default_size: small/' \
		-e 's/^  worker_memory: 0 /  worker_memory: 1536MiB /' config/settings.yaml > bin/test-worker-memory/settings.yaml
	NBSANDBOX_SETTINGS=$(CURDIR)/bin/test-worker-memory/settings.yaml NBSANDBOX_RUN_CONCURRENCY=4 $(COMPOSE) up -d --build --force-recreate nbsandboxd
	NBSANDBOX_TEST_WORKER_MEMORY=1 $(GO) test -tags integration -count=1 -timeout 10m -run '^TestWorkerMemory$$' $(TESTFLAGS) ./tests/integration/; \
		status=$$?; $(COMPOSE) up -d --force-recreate nbsandboxd >/dev/null; exit $$status

KEYCLOAK_COMPOSE := $(COMPOSE) -f deploy/docker-compose.keycloak.yml

.PHONY: test-keycloak
test-keycloak: dev-data ## End-to-end auth with a real Keycloak (tokens, scopes, audience, token exchange) beside the dev stack
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=60s $(KEYCLOAK_COMPOSE) up -d --build
	@for i in $$(seq 120); do curl -sf http://127.0.0.1:8180/realms/nbsandbox/.well-known/openid-configuration >/dev/null && exit 0; sleep 2; done; \
		echo "Keycloak didn't start" >&2; $(KEYCLOAK_COMPOSE) logs --tail 50 keycloak >&2; exit 1
	NBSANDBOX_KEYCLOAK_URL=http://127.0.0.1:8180 NBSANDBOX_RUN_TIMEOUT=60s $(GO) test -tags integration -count=1 -timeout 15m \
		-run '^TestKeycloak' $(TESTFLAGS) ./tests/integration/
	@# Back to the plain dev stack (Keycloak shares nbsandboxd's network, so it goes first).
	$(KEYCLOAK_COMPOSE) stop keycloak
	$(KEYCLOAK_COMPOSE) rm --force keycloak
	$(COMPOSE) up -d

.PHONY: test-packages
test-packages: dev-data runner-image ## A space's own packages, end to end (the dev stack with packages on; builds reach PyPI)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	NBSANDBOX_PACKAGES_ENABLED=true NBSANDBOX_RUN_TIMEOUT=60s $(COMPOSE) up -d --build
	NBSANDBOX_TEST_PACKAGES=1 $(GO) test -tags integration -count=1 -timeout 15m -run '^TestPackages' $(TESTFLAGS) ./tests/integration/
	@# Back to the plain dev stack.
	$(COMPOSE) up -d

# The slow tests: they wait on real limits (CPU share, the run timeout,
# endless output) or scan a whole container (isolation). make report runs
# them; test-quick skips them, with a shorter run timeout, for everyday
# changes.
SLOW_TESTS := ^(TestIsolationSuite|TestCPUFairness|TestEndlessOutput|TestSoak)$$

.PHONY: test-quick
test-quick: dev-data ## Integration tests minus the slow limit and isolation tests (a few minutes; restarts the stack)
	@$(STOP_KIND)
	-@$(CLUSTER) stop >/dev/null 2>&1
	NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=25s $(COMPOSE) up -d --build
	NBSANDBOX_SHUTDOWN_GRACE=5s NBSANDBOX_RUN_TIMEOUT=25s $(GO) test -tags integration -count=1 -timeout 20m \
		-skip '$(SLOW_TESTS)' $(TESTFLAGS) ./tests/integration/

FINDINGS := $(CURDIR)/bin/findings

.PHONY: report
report: ## Run the integration suite and write docs/isolation/isolation-report.md (Docker needed)
	rm -rf "$(FINDINGS)"
	$(MAKE) test-integration REPORT_DIR="$(FINDINGS)" TESTFLAGS=-v
	$(GO) run ./cmd/nbsandbox-report -in "$(FINDINGS)" -out docs/isolation/isolation-report.md -require

# The screenshots of docs/start/tour.md, retaken against the dev stack.
.PHONY: tour
tour: ## Retake the screenshots of docs/start/tour.md (needs make up)
	scripts/tour/run.sh

# The reference report: the suite on Linux with Docker Engine, with runc and
# gVisor's runsc, in a Lima VM (LIMA_VM, default gvisor; docs/isolation/gvisor.md).
.PHONY: report-linux
report-linux: ## Run the integration suite on Linux (Lima VM) with runc and runsc; write docs/isolation/isolation-report-linux.md
	scripts/report-linux.sh

# Production stack on this machine, for verification:
# Caddy on https://localhost:8443, nbsandboxd also on 127.0.0.1:8085.
PROD_DATA ?= $(HOME)/.local/share/nbsandbox-prod
PROD := NBSANDBOX_DATA_DIR="$(PROD_DATA)" NBSANDBOX_USERS="$(PROD_DATA)/users.yaml" NBSANDBOX_SETTINGS=../config/settings.yaml \
	NBSANDBOX_IMAGE=nbsandboxd:prod-local NBSANDBOX_RUNNER_IMAGE=$(RUNNER_IMAGE) NBSANDBOX_HTTP_PORT=8081 NBSANDBOX_HTTPS_PORT=8443 \
	NBSANDBOX_DB_PASSWORD=prod-local-only NBSANDBOX_S3_SECRET_KEY=prod-local-only-secret \
	DOCKER_GID=$${DOCKER_GID:-0} docker compose -f deploy/docker-compose.yml -f deploy/docker-compose.local.yml

.PHONY: prod-local
prod-local: ## Start the production stack locally (Caddy on https://localhost:8443)
	@mkdir -p "$(PROD_DATA)/spaces" && chmod 700 "$(PROD_DATA)"
	@install -m 600 config/users.yaml "$(PROD_DATA)/users.yaml"
	$(PROD) up -d --build --wait

.PHONY: prod-local-down
prod-local-down: ## Stop the local production stack (including the optional Prometheus)
	$(PROD) --profile monitoring down

.PHONY: preflight
preflight: ## Check this host's prerequisites
	@scripts/preflight.sh

.PHONY: probes
probes: ## Regenerate isolation probe notebooks (runner image needed)
	docker run --rm --user "$$(id -u):$$(id -g)" -v "$(CURDIR)/tests/probes":/w -w /w --entrypoint python $(RUNNER_IMAGE) make_probes.py

.PHONY: ui-vendor
ui-vendor: ## Rebuild the web UI's editor bundle (CodeMirror) from internal/ui/vendor-src (Docker, network)
	docker run --rm -v "$(CURDIR)/internal/ui/vendor-src":/src -v "$(CURDIR)/internal/ui/web/vendor":/out \
		--entrypoint sh $(NODE_IMAGE) /src/build.sh

.PHONY: clean
clean: ## Remove build output
	rm -f bin/nbsandboxd coverage.out
