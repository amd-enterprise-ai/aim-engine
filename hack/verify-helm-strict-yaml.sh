#!/usr/bin/env bash
#
# Verify that the generated AIM Engine Helm chart renders through kustomize's
# helmCharts. helm template keeps the last value of a duplicated mapping key,
# such as a hard-coded label that chart.labels sets again, but kustomize parses
# the chart output strictly and refuses the whole chart. The cases together
# enable every optional template, so a duplicate key in any of them fails here.

set -euo pipefail

CHART_DIR="${1:-dist/chart}"
WORK_DIR="$(mktemp -d)"
trap 'rm -rf "${WORK_DIR}"' EXIT

mkdir -p "${WORK_DIR}/charts"
cp -r "${CHART_DIR}" "${WORK_DIR}/charts/aim-engine"

# Renders the chart with the values read from stdin.
render_case() {
    local name="$1"

    {
        cat <<'EOF'
helmCharts:
  - name: aim-engine
    releaseName: aim-engine
    namespace: aim-system
    valuesInline:
EOF
        sed 's/^/      /'
    } >"${WORK_DIR}/kustomization.yaml"

    if ! kustomize build --enable-helm "${WORK_DIR}" >/dev/null; then
        echo "strict YAML render check failed: ${name}" >&2
        exit 1
    fi
}

render_case default <<'EOF'
{}
EOF

# The two collector cases differ only in the gateway provider: kgateway also
# renders the collector's ClusterRole and ClusterRoleBinding.
render_case envoy-gateway-collector <<'EOF'
acceleratorDetector:
  enable: true
certManager:
  enable: true
prometheus:
  enable: true
scaleFromZero:
  gatewayProvider: envoyGateway
  gatewayMetricsCollector:
    management: helm
EOF

render_case kgateway-collector <<'EOF'
acceleratorDetector:
  enable: true
certManager:
  enable: true
prometheus:
  enable: true
scaleFromZero:
  gatewayProvider: kgateway
  gatewayMetricsCollector:
    management: helm
EOF

echo "Strict YAML render check passed."
