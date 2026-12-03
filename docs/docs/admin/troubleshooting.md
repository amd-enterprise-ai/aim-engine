# Troubleshooting

Common issues and diagnostic steps for AIM Engine.

## Service Status

Check the overall status:

```bash
kubectl get aimservice <name> -n <namespace>
```

For detailed diagnostics, inspect conditions and component health:

```bash
kubectl get aimservice <name> -n <namespace> -o jsonpath='{.status.conditions}' | jq
```

## Common Issues

### Service Stuck in "Pending"

The service is waiting for upstream dependencies.

**Check which conditions are blocking readiness:**

```bash
kubectl get aimservice <name> -n <namespace> -o jsonpath='{.status.conditions}' | jq
```

| Blocked Component | Likely Cause |
|------------------|-------------|
| Profile | No profile matched `spec.profile` / `spec.model.name` / `spec.model.image` — verify the profile or model exists, that `model.image` is accessible, and that the model produces deployable profiles |
| RuntimeConfig | Runtime config not found or invalid |

### Service Stuck in "Starting"

Downstream resources are being created but haven't become ready.

**Check the InferenceService:**

```bash
kubectl get inferenceservice -n <namespace> -l aim.eai.amd.com/service.name=<name>
kubectl describe inferenceservice <isvc-name> -n <namespace>
```

**Check pods:**

```bash
kubectl get pods -l serving.kserve.io/inferenceservice=<isvc-name> -n <namespace>
kubectl describe pod <pod-name> -n <namespace>
```

Use the InferenceService name returned by the first command as `<isvc-name>`.

Common causes:

- **Image pull errors** — Wrong image URL or missing imagePullSecrets
- **Insufficient resources** — Not enough GPU, memory, or CPU available
- **PVC not binding** — Storage class doesn't support RWX, or insufficient capacity

### Service Failed with `PodCreationFailed`

The predictor Deployment exists, but the API server or an admission policy refuses its pod. The `InferenceServiceReady` condition and the `Ready` condition give the refusal text:

```bash
kubectl get aimservice <name> -n <namespace> \
  -o jsonpath='{.status.conditions[?(@.type=="InferenceServiceReady")].message}'
```

For a service with `servingAPI: LLMInferenceService`, the refusing Deployment is the workload Deployment `<llminferenceservice>-kserve`, and the condition is `LLMInferenceServiceReady`.

For a service that allocates GPUs through DRA, the pod exists, but its ResourceClaim can't be created. The condition is `InferenceServicePodsReady`, and its message gives the text of the pod's `FailedResourceClaimCreation` event, for example a quota on `gpu.amd.com.deviceclass.resource.k8s.io/devices`.

Common causes:

- **LimitRange**: The service sets a CPU or memory request but no limit, and the namespace LimitRange adds a default limit that is lower than the request. Set `spec.resources.limits` on the service, or change the LimitRange.
- **ResourceQuota**: The pod would exceed a namespace quota.
- **Admission policy**: A ValidatingAdmissionPolicy or an admission webhook refuses the pod. The message usually names the policy or the webhook.

The ReplicaSet controller tries again to create the pod, with an increasing delay. When the cause is removed, the service goes back to `Starting` at the next try. A change to `spec.resources` of the service makes a new ReplicaSet, which tries at once.

### Profile Resolution Fails (v1alpha2)

**`ProfileReady=False` with reason `ProfileNotFound`:**

```bash
# List profiles in the namespace and cluster-scoped
kubectl get aimprofile -n <namespace>
kubectl get aimclusterprofile

# Filter to profiles produced by a specific model
kubectl get aimprofile -n <namespace> \
  -l aim.eai.amd.com/source-model=<model-name> \
  -o custom-columns=NAME:.metadata.name,DEPLOYABLE:.status.deployable,READY:.status.ready
```

Profiles may be filtered out because:

- `status.deployable=false` (base profile — only usable as a derivation source, not as a service target).
- `status.ready=false` (discovery / derivation hasn't completed yet).
- The required accelerator is not present in the cluster.
- `spec.profile.selector` over-narrowed and matched zero profiles.

For `spec.model.image`, the resolver auto-creates a dedicated `AIMModel`; check that the auto-model itself has `deployable > 0`:

```bash
kubectl get aimmodel -n <namespace> -l aim.eai.amd.com/origin=auto-generated
```

### Cache or Artifact Failures

```bash
# Check profile cache
kubectl get aimprofilecache -n <namespace>

# Check artifacts
kubectl get aimartifact -n <namespace>

# Check download job
kubectl get jobs -l aim.eai.amd.com/cache.name=<artifact-name>,aim.eai.amd.com/component=download -n <namespace>
kubectl logs job/<job-name> -n <namespace>
```

Common causes:

- **StorageSizeError** — Model size not yet discovered; typically resolves automatically
- **Download failure** — Network issues, authentication errors, or protocol incompatibility
- **Verification failure** — Files missing or corrupt after download. The downloader automatically retries with a clean state. Check the download job logs for details on which files failed verification
- **PVC binding failure** — Storage class doesn't support `ReadWriteMany`

### A download keeps failing after you add a credential

A `Failed` artifact retries on its own. Its failed Job is removed after it finishes, 5 minutes later for the size check (`aim.eai.amd.com/component=check-size`) and 10 minutes later for the download, and AIM Engine then starts a new one. Each new Job reads the runtime config `spec.caching.env` as it is at that moment, so a credential such as `HF_TOKEN` added there is used by the next retry. To retry at once, delete the failed Job:

```bash
kubectl get aimartifact -n <namespace>
kubectl get jobs -l aim.eai.amd.com/cache.name=<artifact-name> -n <namespace>
kubectl delete job <job-name> -n <namespace>
```

A credential added to the AIMService or AIMProfile `spec.caching.env`, or to a model source `env`, doesn't reach an existing artifact:

- The artifact's `spec.env` is set when the artifact is created.
- A cache uses a matching artifact for the same source whatever its env and status, a `Failed` one included (see [Shared mode](../concepts/caching.md#shared-mode)).
- An AIMService doesn't change the env of an `AIMProfileCache` that already exists, and a Shared cache can have been created by another service that uses the same profile.

To download again with the new env, find the cache and the artifacts it uses, delete the cache, then delete the `Failed` artifact if it is still there:

```bash
kubectl get aimprofilecache -n <namespace>
kubectl get aimprofilecache <cache-name> -n <namespace> -o jsonpath='{.status.artifacts}'
kubectl delete aimprofilecache <cache-name> -n <namespace>
kubectl delete aimartifact <artifact-name> -n <namespace>
```

Deleting a cache also deletes the artifacts it created that aren't `Ready`; an artifact it reused from another cache stays until you delete it. An artifact has no finalizer, and deleting it removes its PVC and Jobs. The AIMService then creates a new cache with its current `spec.caching.env`, and the cache creates a new artifact. A cache that an AIMProfile owns (`spec.caching.enabled`) is recreated by the AIMProfile with its current `spec.caching.env`. Don't delete a `Ready` artifact this way: services may be serving from it.

### LoRA Service Waits for an Adapter Disk

A service that serves LoRA adapters (`adapterMode: dynamic`, or any declared `spec.adapters`) reports `AdaptersReady=False` with reason `ParentLacksAdapterDisk` until its base model `AIMArtifact` has an adapter disk PVC, and `AdapterSubtreeProvisioning` while that PVC is `Pending`. A service that already has a previous adapter disk keeps it mounted and stays `AdaptersReady=True` with `AdaptersStaging`, naming that PVC. See [LoRA adapters — Service stays at `AdaptersReady=False`](../guides/lora-adapters.md#service-stays-at-adaptersreadyfalse).

### Routing Not Working

```bash
# Check HTTPRoute
kubectl get httproute -n <namespace>
kubectl describe httproute <name> -n <namespace>

# Check the gateway
kubectl get gateway -n <gateway-namespace>
```

Common causes:

- Gateway doesn't exist or isn't ready
- `routing.enabled` is not set (check runtime config)
- Gateway namespace mismatch in `gatewayRef`

### Scale-to-Zero Service Rejected (`RoutingRequiredForScaleToZero`)

A service with `spec.minReplicas: 0` reports `ConfigValid=False` and never creates its runtime:

```bash
kubectl get aimservice <name> -o jsonpath='{.status.conditions}' | jq
kubectl get events --field-selector reason=RoutingRequiredForScaleToZero -n <namespace>
```

Cause: scale-from-zero needs routing enabled — the 0->1 activation trigger reads gateway-side Envoy metrics that only exist once an `HTTPRoute` is created. With routing disabled the service could never wake, so AIM Engine rejects the spec.

Fix one of:

- Enable routing on the service (`spec.routing.enabled: true` with a `gatewayRef`), or set a cluster-wide default (`runtimeConfig.routing.enabled`). See [Routing and Ingress](../guides/routing-and-ingress.md).
- Set `minReplicas >= 1` if you don't want scale-to-zero.

See [ScaleToZeroConfig](../reference/conditions.md#scaletozeroconfig) for the full condition reference.

## Operator Logs

View operator logs for detailed error information:

```bash
kubectl logs -n aim-system deployment/aim-engine-controller-manager -f
```

Filter for errors related to a specific resource:

```bash
kubectl logs -n aim-system deployment/aim-engine-controller-manager | \
  jq 'select(.name == "<resource-name>")'
```

## Status Values

| Status | Meaning |
|--------|---------|
| `Pending` | Waiting for upstream dependencies |
| `Starting` | Creating downstream resources |
| `Progressing` | Resources created, waiting for readiness |
| `Running` | Fully operational |
| `Ready` | Resource is ready (for non-service CRDs) |
| `Degraded` | Partially functional |
| `NotAvailable` | Required infrastructure not present |
| `Failed` | Critical failure |

## Next Steps

- [Monitoring](monitoring.md) — Log format and metrics details
- [CLI and Operator Flags](../reference/cli.md) — Enable debug logging
