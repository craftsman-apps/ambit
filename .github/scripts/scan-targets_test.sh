#!/usr/bin/env bash
# Tests the target/render collection loops: the first target (or Kubescape render) fails, the
# rest are still attempted and succeed, and the loop exits non-zero at the end.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 1
fails=0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

digest_a=sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
digest_b=sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
printf 'ghcr.io/example/one@%s\tlinux/amd64\t%s\nghcr.io/example/two@%s\tlinux/arm64\t%s\n' \
  "$digest_a" "$digest_a" "$digest_a" "$digest_b" > "$tmp/targets.txt"
mkdir -p "$tmp/bin"
cat > "$tmp/bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "$DOCKER_LOG"
n=$(wc -l < "$DOCKER_LOG" | tr -d ' ')
if [ "$n" = "1" ]; then exit 1; fi
: > "$DOCKER_MARK"
exit 0
EOF
chmod +x "$tmp/bin/docker"
export DOCKER_LOG="$tmp/docker.log" DOCKER_MARK="$tmp/success.marker"
: > "$DOCKER_LOG"
if PATH="$tmp/bin:$PATH" .github/scripts/scan-targets.sh trivy "$tmp/results" "$tmp/cache" "$tmp/targets.txt" > "$tmp/out" 2>&1; then
  echo "FAIL scan-targets exited 0 when its first target failed"; fails=$((fails + 1))
elif [ "$(wc -l < "$DOCKER_LOG" | tr -d ' ')" != "2" ] || [ ! -f "$DOCKER_MARK" ]; then
  echo "FAIL scan-targets did not attempt the second target after the first failed"; cat "$tmp/out"; fails=$((fails + 1))
elif ! grep -q "trivy ghcr.io/example/one@$digest_a linux/amd64" "$tmp/out"; then
  echo "FAIL scan-targets did not record the failed target"; cat "$tmp/out"; fails=$((fails + 1))
elif ! grep -q "ghcr.io/example/two@$digest_b" "$DOCKER_LOG"; then
  echo "FAIL the second target was not scanned by its child manifest digest"; cat "$DOCKER_LOG"; fails=$((fails + 1))
else
  echo "ok   Trivy collection continues after a failed target and fails at the end"
fi

: > "$DOCKER_LOG"; rm -f "$DOCKER_MARK"
cat > "$tmp/bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "$DOCKER_LOG"
exit 0
EOF
chmod +x "$tmp/bin/docker"
if PATH="$tmp/bin:$PATH" .github/scripts/scan-targets.sh grype "$tmp/results" "$tmp/cache" "$tmp/targets.txt" > "$tmp/out" 2>&1; then
  echo "ok   Grype collection succeeds when every target succeeds"
else
  echo "FAIL Grype collection failed on valid targets"; cat "$tmp/out"; fails=$((fails + 1))
fi
# The Kubescape loop attempts the second render after the first render fails (with a minimal
# chart archive, so the test does not need the chart's downloaded subcharts).
mkdir -p "$tmp/mini-chart/ambit/templates"
cat > "$tmp/mini-chart/ambit/Chart.yaml" <<'EOF'
apiVersion: v2
name: ambit
version: 0.0.1
appVersion: 0.0.1
EOF
cat > "$tmp/mini-chart/ambit/templates/deployment.yaml" <<'EOF'
apiVersion: apps/v1
kind: Deployment
metadata: { name: demo }
spec:
  replicas: 1
  selector: { matchLabels: { app: demo } }
  template:
    metadata: { labels: { app: demo } }
    spec:
      containers:
        - name: demo
          image: example.com/demo:v1
EOF
if helm package "$tmp/mini-chart/ambit" -d "$tmp/chart-dist" >/dev/null 2>&1; then
  archive=$(find "$tmp/chart-dist" -maxdepth 1 -name 'ambit-*.tgz' | head -1)
  : > "$DOCKER_LOG"; rm -f "$DOCKER_MARK"
  cat > "$tmp/bin/docker" <<'EOF'
#!/usr/bin/env bash
echo "$*" >> "$DOCKER_LOG"
n=$(wc -l < "$DOCKER_LOG" | tr -d ' ')
if [ "$n" = "1" ]; then exit 1; fi
: > "$DOCKER_MARK"
exit 0
EOF
  chmod +x "$tmp/bin/docker"
  if PATH="$tmp/bin:$PATH" .github/scripts/kubescape-scan.sh "$archive" "$tmp/ks-results" "$tmp/ks-cache" "$tmp/ks-work" > "$tmp/ks.out" 2>&1; then
    echo "FAIL kubescape-scan exited 0 when the first render failed"; fails=$((fails + 1))
  elif [ "$(wc -l < "$DOCKER_LOG" | tr -d ' ')" != "2" ] || [ ! -f "$DOCKER_MARK" ] || [ ! -s "$tmp/ks-results/kubescape-expected-all.json" ]; then
    echo "FAIL kubescape-scan did not attempt the second render after the first failed"; cat "$tmp/ks.out"; fails=$((fails + 1))
  else
    echo "ok   Kubescape collection continues after a failed render and writes both expected resource files"
  fi
else
  echo "FAIL helm package of the minimal test chart failed in scan-targets_test"; fails=$((fails + 1))
fi

[[ $fails == 0 ]] && echo "PASS scan-targets_test" || exit 1
