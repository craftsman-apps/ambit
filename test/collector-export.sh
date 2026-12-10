#!/usr/bin/env bash
# evidence.export.otlp with the chart's own collector config in its pinned image: the allow-list at every level, headers, TLS,
# a dead and a slow receiver. No cluster; needs Docker, helm and uv. Never sends anything outside this machine.
set -euo pipefail
cd "$(dirname "$0")/.."
exec uv run --no-project --with pyyaml --with opentelemetry-proto --with cryptography python test/collector_export.py
