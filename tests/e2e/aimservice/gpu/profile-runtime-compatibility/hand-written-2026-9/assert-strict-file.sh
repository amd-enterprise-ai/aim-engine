#!/usr/bin/env bash
# Asserts that the hand-written PROFILE has no profile YAML contract and that
# its projected profile file uses the strict v1 metadata fields only.

set -euo pipefail

NAMESPACE="${NAMESPACE:?NAMESPACE is required}"
PROFILE="${PROFILE:?PROFILE is required}"

fail() {
  echo "ERROR: $*" >&2
  exit 1
}

profile_json="$(kubectl -n "$NAMESPACE" get aimprofiles.v1alpha2.aim.eai.amd.com "$PROFILE" -o json)"
contract="$(jq -r '.metadata.annotations["aim.eai.amd.com/profile-yaml-contract"] // empty' <<<"$profile_json")"
[[ -z "$contract" ]] || fail "$PROFILE has a profile YAML contract: $contract"

runtime="$(jq -r '.status.projectedRuntimeName // empty' <<<"$profile_json")"
[[ -n "$runtime" ]] || fail "$PROFILE has no projected runtime"
profile_yaml="$(kubectl -n "$NAMESPACE" get configmap "$runtime" -o json | jq -r '.data | to_entries[0].value')"
echo "$profile_yaml"

for field in accelerator_model accelerator_type accelerator_count engine metric precision type; do
  grep -Eq "^  ${field}:" <<<"$profile_yaml" || fail "the profile file lacks $field"
done
for field in gpu gpu_count manual_selection_only; do
  if grep -Eq "^  ${field}:" <<<"$profile_yaml"; then
    fail "the profile file has $field, which the strict format leaves out"
  fi
done
