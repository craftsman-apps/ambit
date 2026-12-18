#!/usr/bin/env bash
# The kind cluster of the release run (release-proof.yml): one cluster at a time, always named ambit (the name that
# kind/cluster.yaml, the Makefile and the test scripts use; the cluster of the maintainer's computer is not here).
#   .github/scripts/proof-cluster.sh create    kind config with the Docker Hub mirror (as the e2e job of ci.yml), CoreDNS, the test images
#   .github/scripts/proof-cluster.sh delete
# create needs RUNNER_TEMP/kind-cluster.yaml (the workflow writes it), the images ambit-console:dev, ambit-whoami:dev, ambit-tokenhash:dev,
# ambit-oauthtest:dev and ambit-stderrecho:dev in Docker, and RUNNER_TEMP/thirdparty/agentgateway.tar (hack/thirdparty-cache.sh).
# With RUNNER_JSON it also records the kind and Kubernetes versions in runner.json.
set -euo pipefail
case "${1:-}" in
  create)
    kind create cluster --name ambit --config "$RUNNER_TEMP/kind-cluster.yaml" --wait 120s
    # Docker Hub images come through Google's mirror, then Docker Hub itself (the e2e job of ci.yml, #293).
    docker exec ambit-control-plane sh -c 'mkdir -p /etc/containerd/certs.d/docker.io && printf "%s\n" \
      "server = \"https://registry-1.docker.io\"" "[host.\"https://mirror.gcr.io\"]" "  capabilities = [\"pull\", \"resolve\"]" \
      > /etc/containerd/certs.d/docker.io/hosts.toml'
    make kind-up   # the cluster exists, so this only adds the CoreDNS rule for *.localtest.me
    kind load image-archive "$RUNNER_TEMP/thirdparty/agentgateway.tar" --name ambit
    kind load docker-image ambit-console:dev ambit-whoami:dev ambit-tokenhash:dev ambit-oauthtest:dev ambit-stderrecho:dev --name ambit
    # The third-party images of the install and the suites, pulled in the background while the install starts.
    nohup test/prepull.sh > "$RUNNER_TEMP/prepull.log" 2>&1 &
    if [[ -n "${RUNNER_JSON:-}" ]]; then
      python3 -I .github/scripts/proof-runner.py set "$RUNNER_JSON" \
        "kind_version=$(kind version | sed -n '1p')" \
        "kubernetes_version=$(kubectl version -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)["serverVersion"]["gitVersion"])')"
    fi
    ;;
  delete)
    kind delete cluster --name ambit
    ;;
  *) echo "usage: proof-cluster.sh create|delete" >&2; exit 2 ;;
esac
