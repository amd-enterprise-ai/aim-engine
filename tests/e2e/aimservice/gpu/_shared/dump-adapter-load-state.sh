#!/usr/bin/env bash
# Print an AIMService's adapter status, its AdapterLoadObserved condition, and
# each predictor pod's own /v1/models response, so a failed load state
# assertion shows whether the operator or the inference engine is at fault.
#
# Required env:
#   NAMESPACE    Namespace of the AIMService.
#   AIM_SERVICE  AIMService name.
set -uo pipefail

NAMESPACE="${NAMESPACE:?NAMESPACE is required}"
AIM_SERVICE="${AIM_SERVICE:?AIM_SERVICE is required}"

echo "== AIMService ${AIM_SERVICE} status.adapters"
kubectl get aimservice -n "$NAMESPACE" "$AIM_SERVICE" -o jsonpath='{.status.adapters}' || true
echo
echo "== AIMService ${AIM_SERVICE} AdapterLoadObserved condition"
kubectl get aimservice -n "$NAMESPACE" "$AIM_SERVICE" \
  -o jsonpath='{.status.conditions[?(@.type=="AdapterLoadObserved")]}' || true
echo
for pod in $(kubectl get pods -n "$NAMESPACE" \
  -l "aim.eai.amd.com/service.name=${AIM_SERVICE},app.kubernetes.io/component=inference" -o name); do
  echo "== ${pod} in-pod /v1/models"
  kubectl exec -n "$NAMESPACE" "$pod" -c kserve-container -- python3 -c '
import urllib.request
print(urllib.request.urlopen("http://127.0.0.1:8000/v1/models", timeout=5).read().decode())
' || true
done
