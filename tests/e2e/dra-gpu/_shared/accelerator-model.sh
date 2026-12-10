#!/usr/bin/env bash
# Prints the AcceleratorDetector model (for example MI325X) of a node whose
# gpu.amd.com ResourceSlices publish at least GPUS whole GPUs, so that the
# tests write a profile for the DRA GPUs of the cluster they run on.
set -euo pipefail

node=$(kubectl get resourceslices -o json | jq -r --argjson want "$GPUS" '
  [.items[] | select(.spec.driver == "gpu.amd.com")
    | {node: .spec.nodeName,
       n: ([.spec.devices[]? | select(.attributes.partitionProfile.string // "" | startswith("spx"))] | length)}]
  | group_by(.node) | map({node: .[0].node, n: (map(.n) | add)})
  | map(select(.n >= $want)) | first.node // ""')
if [ -z "$node" ]; then
  echo "ERROR: no node publishes $GPUS whole GPUs in gpu.amd.com ResourceSlices" >&2
  kubectl get resourceslices >&2
  exit 1
fi

# The detector labels the model as feature.node.kubernetes.io/aim-accelerator.<MODEL>,
# next to the dotted vendor, partitioning-scheme and mixed-models labels.
model=$(kubectl get node "$node" -o json | jq -r '.metadata.labels | keys[]
  | select(startswith("feature.node.kubernetes.io/aim-accelerator."))
  | ltrimstr("feature.node.kubernetes.io/aim-accelerator.")
  | select(test("^[A-Z0-9]+$") and . != "GPU")' | head -n1)
if [ -z "$model" ]; then
  echo "ERROR: node $node has no AcceleratorDetector model label" >&2
  exit 1
fi
echo "node $node has $GPUS or more whole $model GPUs" >&2
printf '%s' "$model"
