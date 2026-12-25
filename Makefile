NS ?= ambit-system
CONTROLLER_GEN_VERSION ?= v0.22.0
GATEWAY_API_VERSION ?= v1.7.1
AGENTGATEWAY_VERSION ?= v1.8.1
TOOLHIVE_VERSION ?= 0.81.0
ARGOCD_CHART_VERSION ?= 10.9.4
# API server and etcd binaries for the integration tests (controller-runtime envtest).
ENVTEST_K8S_VERSION ?= 1.37.0
SETUP_ENVTEST ?= sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.2-0.20260929093216-dc84738577d1
CRDS := charts/ambit-crds
KIND_CLUSTER ?= ambit
IMAGE ?= ambit-console:dev

.PHONY: argocd-images preset-live verify-upgrade restore-pins contracts kind-up kind-down deps lint web test-go precheck ci-scripts-test envtest-assets argocd metrics-server proto image install install-crds test test-ui test-presidio generate vendor-crds

# Browser tests (Playwright) against the running kind install; needs the LLM test catalog (make test STEPS=3).
# AMBIT_E2E_CONTEXT names the cluster for every kubectl call in the tests (web/e2e/kube.ts); they refuse to run without it.
test-ui:
	pw=$$(test/adminpw.sh $(NS) kind-$(KIND_CLUSTER)) && cd web && AMBIT_E2E_CONTEXT=kind-$(KIND_CLUSTER) AMBIT_ADMIN_PASSWORD=$$pw npx playwright test $(UI_ARGS)

# Ambit's own CRDs and deepcopy code, from api/v1alpha1.
generate:
	go run sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_GEN_VERSION) object paths=./api/... crd:crdVersions=v1 output:crd:dir=$(CRDS)/templates/ambit
	uv run --no-project --with pyyaml python hack/keep_crds.py $(CRDS)/templates/ambit/*.yaml
	cp $(CRDS)/templates/ambit/*.yaml internal/validate/crds/  # embedded by `ambit validate`

# Third-party CRDs, vendored at pinned versions and applied outside Helm (see deploy/crds/README.md).
vendor-crds:
	rm -f deploy/crds/*.yaml
	curl -sSfL -o deploy/crds/gateway-api-standard-$(GATEWAY_API_VERSION).yaml https://github.com/kubernetes-sigs/gateway-api/releases/download/$(GATEWAY_API_VERSION)/standard-install.yaml
	helm template agentgateway-crds oci://cr.agentgateway.dev/charts/agentgateway-crds --version $(AGENTGATEWAY_VERSION) > deploy/crds/agentgateway-crds-$(AGENTGATEWAY_VERSION).yaml
	helm template toolhive-operator-crds oci://ghcr.io/stacklok/toolhive/toolhive-operator-crds --version $(TOOLHIVE_VERSION) > deploy/crds/toolhive-crds-$(TOOLHIVE_VERSION).yaml

install-crds:
	kubectl apply --server-side --force-conflicts -f deploy/crds/ >/dev/null
kind-up:
	kind get clusters | grep -qx $(KIND_CLUSTER) || kind create cluster --config kind/cluster.yaml --wait 120s
	./kind/coredns-rewrite.sh $(NS)

# Go code for agentgateway's ExtMcp guardrail protocol (proto/ext_mcp.proto, from agentgateway v1.5.0).
PROTO_BIN := $(CURDIR)/bin
proto:
	GOBIN=$(PROTO_BIN) go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.12
	GOBIN=$(PROTO_BIN) go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.6.2
	PATH=$(PROTO_BIN):$$PATH go run github.com/bufbuild/buf/cmd/buf@v1.73.0 generate

# Argo CD v3.5.3 with Ambit's health check, for GitOps mode (step 4c).
argocd:
	@set -e; d=$$(mktemp -d); trap 'rm -rf "$$d"' EXIT; \
	  .github/scripts/retry-network.sh "helm pull argo-cd" helm pull argo-cd --repo https://argoproj.github.io/argo-helm --version $(ARGOCD_CHART_VERSION) -d "$$d" >/dev/null; \
	  helm upgrade --install argocd "$$d"/argo-cd-*.tgz \
	  -n argocd --create-namespace -f deploy/argocd/values-kind.yaml \
	  $(foreach k,Model Server AccessRule,--set-file 'configs.cm.resource\.customizations\.health\.ambitproject\.dev_$(k)=deploy/argocd/health.lua') \
	  --wait --timeout 5m

# The images of that Argo CD install, one per line (test/gitops/init-argocd.sh pulls them first, with retries).
argocd-images:
	@set -e; d=$$(mktemp -d); trap 'rm -rf "$$d"' EXIT; \
	  .github/scripts/retry-network.sh "helm pull argo-cd" helm pull argo-cd --repo https://argoproj.github.io/argo-helm --version $(ARGOCD_CHART_VERSION) -d "$$d" >/dev/null; \
	  out=$$(helm template argocd "$$d"/argo-cd-*.tgz \
	  -n argocd -f deploy/argocd/values-kind.yaml); \
	  echo "$$out" | sed -nE 's/^[[:space:]-]*image:[[:space:]]*"?([^"[:space:]]+)"?.*/\1/p' | sort -u

# metrics-server v0.9.0 (chart 3.14.0) for `kubectl top` in the step 10 soak. kind kubelets use
# self-signed certificates, hence --kubelet-insecure-tls (kind only).
metrics-server:
	@set -e; d=$$(mktemp -d); trap 'rm -rf "$$d"' EXIT; \
	  .github/scripts/retry-network.sh "helm pull metrics-server" helm pull metrics-server --repo https://kubernetes-sigs.github.io/metrics-server/ --version 3.14.0 -d "$$d" >/dev/null; \
	  helm upgrade --install metrics-server "$$d"/metrics-server-*.tgz \
	  -n kube-system --set 'args={--kubelet-insecure-tls}' --wait --timeout 5m

kind-down:
	kind delete cluster --name $(KIND_CLUSTER)

deps:
	helm dependency update charts/ambit

# CI restores charts/ambit/charts/ from its cache (hack/thirdparty-cache.sh) and sets DEPS= to skip the download.
DEPS ?= deps

lint: $(DEPS)
	helm lint charts/ambit-crds
	helm lint charts/ambit -f charts/ambit/values-kind.yaml

web:
	cd web && npm ci --no-fund --no-audit && npm run build

# The console embeds web/dist, so Go builds need the front end built first.
# Unit and integration tests; envtest-assets prints where the API server binaries are.
test-go: web
	go vet ./... && KUBEBUILDER_ASSETS="$$($(MAKE) -s envtest-assets)" go test -count=1 ./...

# Local checks before you push: only what the changed files need (docs/maintainers/merging.md, "Before you push").
# Reads the files changed against origin/main, the uncommitted changes and the new files; prints a summary and exits
# non-zero on a failed check. PRECHECK_ARGS: for example `make precheck PRECHECK_ARGS=--plan` lists the checks only.
precheck:
	hack/precheck.sh $(PRECHECK_ARGS)

# Script tests that need no cluster: every .github/scripts/*_test.sh, the light test/*_test.sh tests and the test of precheck.
# Fetches the chart dependencies when missing, because chart-images_test.sh renders and packages the chart.
ci-scripts-test:
	@set -e; \
	if ! ls charts/ambit/charts/*.tgz >/dev/null 2>&1; then $(MAKE) deps; fi; \
	for t in .github/scripts/*_test.sh test/*_test.sh hack/precheck_test.sh hack/queue-pr_test.sh hack/wait-pr_test.sh; do echo "== $$t"; "$$t"; done; \
	echo "== test/oauthtest/refusal_test.py"; python3 test/oauthtest/refusal_test.py; \
	echo "== test/oauthtest/person_test.py"; python3 test/oauthtest/person_test.py

envtest-assets:
	@go run $(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) -p path

image:
	docker build -t $(IMAGE) .
	docker build -t ambit-whoami:dev -f test/whoami/Dockerfile .  # test-only MCP server (step 5)
	docker build -t ambit-tokenhash:dev -f test/tokenhash/Dockerfile .  # test-only MCP image server (step 5)
	docker build -t ambit-oauthtest:dev -f test/oauthtest/Dockerfile .  # test-only identity provider and console API (step oauth)
	docker build -t ambit-stderrecho:dev -f test/stderrecho/Dockerfile .  # test-only stdio MCP server that writes its input to stderr (step stderr)
	kind load docker-image $(IMAGE) ambit-whoami:dev ambit-tokenhash:dev ambit-oauthtest:dev ambit-stderrecho:dev --name $(KIND_CLUSTER)

install: $(DEPS) install-crds
	helm upgrade --install ambit-crds charts/ambit-crds -n $(NS) --create-namespace --wait
	helm upgrade --install ambit charts/ambit -n $(NS) -f charts/ambit/values-kind.yaml --wait --timeout 5m

# Presidio recall test for columnar JSON (decision D7, issue #204). Starts the pinned Presidio analyzer in
# Docker (the first start takes about a minute), runs the test against it and removes the container.
# It holds the shared kind lock because the machine has memory for one such set at a time.
PRESIDIO_IMAGE ?= mcr.microsoft.com/presidio-analyzer:2.2.362
PRESIDIO_PORT ?= 5302
test-presidio:
	lockf -k /tmp/ambit-kind.lock sh -c 'docker rm -f ambit-presidio-test >/dev/null 2>&1; \
	  trap "docker rm -f ambit-presidio-test >/dev/null 2>&1" EXIT; \
	  docker run -d --name ambit-presidio-test -p 127.0.0.1:$(PRESIDIO_PORT):3000 $(PRESIDIO_IMAGE) >/dev/null && \
	  for i in $$(seq 1 90); do curl -sf http://127.0.0.1:$(PRESIDIO_PORT)/health >/dev/null && break; sleep 2; done && \
	  curl -sf http://127.0.0.1:$(PRESIDIO_PORT)/health >/dev/null && \
	  AMBIT_PRESIDIO_TEST_URL=http://127.0.0.1:$(PRESIDIO_PORT) go test -count=1 -v -run TestPresidioRecall ./internal/guard'

STEPS ?= 0 1 2 3 3b 3c 4a 4b 4c 4d 5 6 7 8 9 10 12 keys ext args fallback compress savings guardrec guard sa agents agentconn stderr evidence collectorcreds fd platforms rotate refusal attack1 attack2 capture oauth
# make test            -> every step; make test STEPS=3b -> one step (each sets up what it needs)
test:
	@for s in $(STEPS); do ./test/step$$s.sh $(NS) || exit 1; done

# Does Ambit still work with a new version of one component? e.g.
#   make verify-upgrade COMPONENT=agentgateway VERSION=v1.6.0-alpha.2
# Upgrades the kind cluster under traffic, checks contracts and acceptance steps, then restores the pins.
verify-upgrade:
	test/upgrade.sh $(COMPONENT) $(VERSION) $(if $(UPGRADE_STEPS),"$(UPGRADE_STEPS)")

# Put the pinned versions back after an interrupted upgrade check.
restore-pins: install-crds
	helm upgrade ambit charts/ambit -n $(NS) -f charts/ambit/values-kind.yaml -f test/keycloak/values-sso.yaml --wait --timeout 6m

# The specific things Ambit relies on in the components it ships, against what is installed now.
contracts:
	test/contracts.sh

# Live checks of every verified preset with the maintainer's test accounts (docs/maintainers/preset-testing.md).
preset-live:
	go run ./cmd/presetcheck live $(APP)
