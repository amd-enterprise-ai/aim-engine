#!/usr/bin/env bash
# Asserts that SERVICE runs exactly one ready predictor pod whose `gpus` claim
# holds GPUS devices of its own node, with one deviceID when GPUS > 1, reserved
# for it, that the container sees exactly those GPUs, and that vLLM runs with
# tensor parallel size GPUS.
set -euo pipefail

POD=""
for _ in $(seq 1 120); do
  read -r count POD < <(kubectl get pods -n "$NAMESPACE" -l "aim.eai.amd.com/service=$SERVICE,component=predictor" -o json |
    jq -r '.items as $all | "\($all | length) \([$all[] | select(.metadata.deletionTimestamp == null)
      | select(any(.status.conditions[]?; .type == "Ready" and .status == "True")) | .metadata.name] | first // "")"')
  [ "$count" = 1 ] && [ -n "$POD" ] && break
  POD=""
  sleep 5
done
[ -n "$POD" ] || { echo "ERROR: want one ready predictor pod for $SERVICE"; kubectl get pods,resourceclaims -n "$NAMESPACE" -o wide; exit 1; }

pod_json=$(kubectl get pod -n "$NAMESPACE" "$POD" -o json)
node=$(jq -r '.spec.nodeName' <<<"$pod_json")
claims=$(jq -r '[.spec.resourceClaims[]?.name] | join(",")' <<<"$pod_json")
limit=$(jq -r '[.spec.containers[] | select(.name == "kserve-container") | .resources.limits["amd.com/gpu"] // empty] | first // ""' <<<"$pod_json")
echo "pod=$POD node=$node claims=[$claims] amd.com/gpu limit=[$limit]"
[ "$claims" = "gpus" ] || { echo "ERROR: predictor should claim gpus"; exit 1; }
[ -z "$limit" ] || { echo "ERROR: DRA predictor requests amd.com/gpu"; exit 1; }

claim=$(jq -r '.status.resourceClaimStatuses[] | select(.name == "gpus") | .resourceClaimName' <<<"$pod_json")
claim_json=$(kubectl get resourceclaim -n "$NAMESPACE" "$claim" -o json)
devices=$(jq -r '[.status.allocation.devices.results[].device] | join(" ")' <<<"$claim_json")
pools=$(jq -r '[.status.allocation.devices.results[].pool] | unique | join(" ")' <<<"$claim_json")
reserved=$(jq -r '[.status.reservedFor[].name] | join(" ")' <<<"$claim_json")
echo "claim=$claim devices=[$devices] pools=[$pools] reservedFor=[$reserved]"
[ "$(wc -w <<<"$devices")" -eq "$GPUS" ] || { echo "ERROR: claim should hold $GPUS devices"; exit 1; }
[ "$pools" = "$node" ] || { echo "ERROR: devices should all come from the pool of $node"; exit 1; }
[ "$reserved" = "$POD" ] || { echo "ERROR: claim should be reserved for $POD"; exit 1; }

if [ "$GPUS" -gt 1 ]; then
  constraint=$(jq -r '[.spec.devices.constraints[]?.matchAttribute] | join(",")' <<<"$claim_json")
  [ "$constraint" = "gpu.amd.com/deviceID" ] || { echo "ERROR: claim constraints [$constraint], want matchAttribute gpu.amd.com/deviceID"; exit 1; }
fi

gpus=$(kubectl exec -n "$NAMESPACE" "$POD" -c kserve-container -- sh -c 'ls /dev/dri | grep -c "^renderD"')
echo "render nodes visible in the container: $gpus"
[ "$gpus" -eq "$GPUS" ] || { echo "ERROR: container sees $gpus GPUs, want $GPUS"; exit 1; }

# The AIM runtime logs the vLLM command line it starts. Buffered, because grep -q
# closing the pipe early fails kubectl under pipefail.
logs=$(kubectl logs -n "$NAMESPACE" "$POD" -c kserve-container --tail=-1)
if ! grep -q -- "--tensor-parallel-size $GPUS " <<<"$logs"; then
  echo "ERROR: vLLM was not started with --tensor-parallel-size $GPUS"
  grep -o -- '--tensor-parallel-size [0-9]*' <<<"$logs" | sort | uniq -c
  exit 1
fi
echo "vLLM runs with --tensor-parallel-size $GPUS"
