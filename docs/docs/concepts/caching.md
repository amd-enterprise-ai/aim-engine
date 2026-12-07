# Model Caching

AIM Engine pre-downloads model artifacts to persistent volumes so inference services can start without waiting on registry pulls. The caching system is hierarchical, deduplicates downloads within a namespace, and is driven from each `AIMService`'s resolved profile.

:::{admonition} v1alpha2
:class: note

This page documents the `AIMProfileCache` flow used by v1alpha2 services.
:::

:::{admonition} Deprecated embedded S3 cache
:class: warning

`AIMRuntimeConfig.spec.artifactCache` is retained temporarily so existing manifests remain valid, but it no longer has any effect. The former behavior that rewrote `hf://` sources to an internal S3 cache has been removed. Use direct `s3://` model sources with `spec.artifact.s3` connection settings instead. The `AIMProfileCache` flow documented here is separate and remains supported.
:::

## Resources

The cache hierarchy uses three v1alpha2 resources plus the underlying Kubernetes objects:

| Resource | Scope | Role |
|---|---|---|
| `AIMService` | Namespace | Triggers cache creation via `spec.caching.mode`. Resolves a profile, then creates or reuses an `AIMProfileCache` for it. |
| `AIMProfileCache` | Namespace | Groups one `AIMArtifact` per `modelSources[]` entry on the referenced profile. |
| `AIMArtifact` | Namespace | Manages the actual download — a `Job` writing to a `PVC`. |

```
AIMService
   └── AIMProfileCache    (created or reused)
          └── AIMArtifact(s)    (created or reused)
                 └── PVC + Download Job
```

`AIMProfileCache.spec.profileName` + `profileScope` identifies which profile's `modelSources` to materialise. The cache controller looks up the namespace `AIMProfile` first when `profileScope: Namespace`, or directly the cluster `AIMClusterProfile` when `profileScope: Cluster`.

## Caching modes

`AIMProfileCache` runs in one of two modes, controlling artifact ownership:

| Mode | Artifact ownerReferences | Sharing | Set by |
|---|---|---|---|
| `Shared` (default) | None (orphan) | Reused across services and caches in the namespace | `AIMService.spec.caching.mode: Shared` (default) |
| `Dedicated` | Owned by the `AIMProfileCache` | Exclusive to this service | `AIMService.spec.caching.mode: Dedicated` |

### Shared mode

The cache and its artifacts persist independently of any single service. When a service is deleted, the shared cache stays around so subsequent services that resolve to the same profile reuse it immediately.

The deduplication boundary is per-namespace:

- The cache controller finds an existing shared `AIMProfileCache` for the same profile and reuses it (no new cache resource).
- If a new cache is created, it reuses an existing shared `AIMArtifact` in the namespace for each model source instead of downloading it again. An artifact is reused when:
    - its `sourceUri` is the model source's;
    - its `downloadFilter` selects the same files as the model source's: an artifact with no filter serves a source with no filter, and equal filters match regardless of glob order. An artifact with `downloadFilter: {}` holds the whole repository and serves any source with the same `sourceUri`;
    - it has the cache's storage class, when the cache sets one;
    - for an `s3://` source, it uses the same runtime config as the cache.

  Env doesn't affect reuse: an artifact downloaded with other credentials or downloader settings is reused as it is. The env only goes into the name of an artifact the cache creates. An adapter disk doesn't affect reuse either: an adapter-enabled `AIMService` adds one to whichever `AIMArtifact` the `AIMProfileCache` uses.
- When more than one artifact matches a model source, the cache uses the one with the best status, even a `Failed` one (see [A download keeps failing after you add a credential](../admin/troubleshooting.md#a-download-keeps-failing-after-you-add-a-credential)). On a tie, the `AIMProfileCache` keeps the `AIMArtifact` it already lists in `status.artifacts`, so its services keep mounting the same PVC; if none is listed, the alphabetically first name wins.

Result: multiple services that share a profile fan in onto a single set of `AIMArtifact`s, one download per artifact per namespace.

### Dedicated mode

The cache is owner-referenced by the service; its artifacts are owner-referenced by the cache. Deleting the service triggers Kubernetes garbage collection of both the cache and its artifacts (including their PVCs).

Useful when:

- You want a guaranteed, exclusive copy of the model — no risk of a quota-eviction round freeing a PVC out from under a long-running workload.
- You want all storage cleaned up automatically when the service is deleted.

Dedicated caches never share artifacts across caches. Two dedicated services on the same profile each get their own full download.

## Creation flow

When an `AIMService` reaches the cache step in its reconcile pipeline:

1. **Resolve profile.** The service has already produced `status.resolvedProfile`. The cache controller reads `spec.modelSources` from that profile.
2. **Lookup or create cache.**
    - `Shared` mode: list shared `AIMProfileCache` objects in the namespace by profile name + scope. Reuse if one exists; otherwise create a new one with `mode: Shared` and no owner.
    - `Dedicated` mode: create a new `AIMProfileCache` owned by the service, with `mode: Dedicated`.
3. **Lookup or create artifacts.** For each `modelSources[]` entry, a Shared cache reuses a matching shared artifact (see [Shared mode](#shared-mode)) or creates one; a Dedicated cache uses only artifacts it owns. A new artifact's name is derived from the source URI, env, storage class and download filter.
4. **Wait for `Ready`.** The cache's `ArtifactsReady` condition flips `True` when every constituent artifact is `Ready`.
5. **Mount.** The service mounts the underlying PVCs into the `InferenceService` pod spec.

The service's `ProfileCacheReady` condition mirrors the cache's `ArtifactsReady` until everything's downloaded.

## Profile-level caching

Namespace-scoped `AIMProfile` resources can themselves request caching:

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMProfile
metadata:
  name: qwen-qwen3-32b-mi300x-fp8-latency
  namespace: ml-team
spec:
  # ...
  caching:
    enabled: true
```

When `spec.caching.enabled: true`, the profile controller creates a shared `AIMProfileCache` for that profile on its own — no service required. This is the standalone pre-warm pattern: the cache is in place before any service references the profile.

Cluster-scoped `AIMClusterProfile` resources cannot enable caching directly (cluster-scoped caches not yet implemented). They get cached only when a service in some namespace resolves to them.

## Cache status

`AIMProfileCache` uses the standard AIM status values:

| Status | Meaning |
|---|---|
| `Pending` | Cache created; lookup or reconciliation pending |
| `Progressing` | One or more artifacts are still downloading |
| `Ready` | All artifacts are `Ready` |
| `Degraded` | At least one artifact failed but others are usable |
| `NotAvailable` | Referenced profile not found or not ready |
| `Failed` | Cache build failed (config error, missing dependency) |

### Conditions

| Condition | Reasons |
|---|---|
| `ProfileFound` | `ProfileResolved`, `ProfileNotFound` |
| `ArtifactsReady` | `AllCachesReady`, `CreatingCaches`, `CachesNotReady`, `NoCaches` |
| `ArtifactsReplacing` | `ReplacingArtifacts`, `ReplacementFailed`, `ArtifactsReplaced` |

`status.artifacts` is a map from logical artifact name to the resolved `AIMArtifact` reference (`name`, `uid`).

### Replacing an artifact

When a model source's `downloadFilter` changes so the artifact a cache serves no longer selects the right files, the cache keeps serving that artifact while it creates and downloads one that matches. `status.artifacts` and `ArtifactsReady` follow the served artifact, so the cache and its services stay `Ready` during the download. `ArtifactsReplacing` is `True` and names both artifacts: `ReplacingArtifacts` with the replacement's status while it is created or downloads, and `ReplacementFailed` with the download error if the replacement fails or its download stalls (`Degraded`). In both cases the served artifact stays in use.

Once the replacement is `Ready`, the cache switches `status.artifacts` to it, sets `ArtifactsReplacing` to `False` with reason `ArtifactsReplaced`, and emits an event naming the old and new artifacts. Services then mount the new artifact's PVC. A replacement inherits the served artifact's adapter disk, so LoRA services find a disk on the new artifact; they stage their adapters onto it after the switch and keep mounting the old artifact's adapter disk until they are staged.

The served artifact is kept only while it is still `Ready`, not being deleted, has the same `sourceUri`, could still be adopted by the cache, and, for `s3://` sources, uses the cache's runtime config. Otherwise the cache moves to the replacement and is not ready until it finishes. A served artifact that drops out of `Ready` even briefly is not picked up again, because the cache no longer lists it. The switch does not delete the old artifact; see [Upgrading](../admin/upgrading.md#download-filters-declared-by-aim-images) for reclaiming it.

Both copies exist until the old artifact is deleted, so a replacement needs storage for a second copy of the model. The artifact the cache is serving counts as in use for [artifact storage quotas](../admin/storage-configuration.md#storage-quotas) and is never evicted to make room for its replacement: if the quota has no space left, the replacement is blocked with `StorageQuotaExceeded` and the cache keeps serving the old artifact.

## Deletion behaviour

Deletion follows Kubernetes ownership. AIM finalizers also delete **non-Ready** caches and artifacts so a Failed/Pending cache never blocks recreation.

### When an AIMService is deleted

- **Dedicated cache** owned by the service: garbage-collected with the service. Artifacts and PVCs go too.
- **Shared cache** referenced by the service: untouched. Other services may still use it.
- **Service finalizer**: deletes any caches the service created (by label) that are **not Ready**, so stuck Pending/Progressing/Failed caches don't block a future service from creating a new one.

### When an AIMService moves to another AIMProfile

- **Dedicated cache** for the old AIMProfile: deleted once the predictor rollout onto the new AIMProfile finishes, so no running pod still mounts its PVC.
- **Shared cache** for the old AIMProfile: untouched.

### When an AIMProfile is deleted

- Profile-owned caches (created via `spec.caching.enabled: true`) are garbage-collected with the profile.
- Service-created shared caches that referenced this profile go `NotAvailable` (`ProfileFound=False / ProfileNotFound`) but are not deleted automatically; clean them up manually if you want to free the PVCs.

### When an AIMProfileCache is deleted

- **Dedicated**: artifacts are GC'd with the cache.
- **Shared**: the cache finalizer deletes any **not-Ready** artifacts it created (by label). **Ready** shared artifacts persist so other caches can reuse them.

### When an AIMArtifact is deleted

- Its PVC and any download `Job` are garbage-collected (they're owned by the artifact).
- Any inference pod still mounted on the PVC keeps it bound until the pod terminates.

## Storage quota and eviction

AIM Engine supports storage quotas that cap total PVC space consumed by AIMArtifacts. When a new artifact would exceed the configured limit, the controller either evicts lower-priority artifacts to free space or blocks the new artifact until capacity is available.

### How eviction works

Only **Shared**, **Ready** artifacts with a `retentionPriority` (set on the artifact or via `defaultRetentionPriority` in runtime config) are evictable. The controller evicts the minimum needed, starting with the lowest priority. Artifacts referenced by an active `AIMProfileCache` are never evicted.

```
Eviction order:
  1. Lowest retentionPriority value first
  2. Among equal priorities, oldest creationTimestamp first
```

When nothing evictable can free enough space, the new artifact is blocked with a `StorageQuotaExceeded` condition. That condition propagates up through `AIMProfileCache` and `AIMService` so users see the root cause at the layer they look at.

### Dedicated vs shared

Only **Shared** artifacts are eligible for eviction. **Dedicated** artifacts belong to a single service — removing them would break it, so the eviction routine skips them.

For configuration details, see [Storage Quotas](../admin/storage-configuration.md#storage-quotas).

## Manual cache management

Most caching is implicit (services drive it via `spec.caching`). Manual entry points:

- **Pre-warm a profile** by setting `AIMProfile.spec.caching.enabled: true` and applying the profile before any service.
- **Create an `AIMArtifact` directly** to materialise a single source URI; it's deduplicated against existing shared artifacts.
- **Cleanup**: Ready shared artifacts have no owner and are not GC'd. Delete them manually to free space.

### Pre-warm with `AIMProfile.spec.caching.enabled`

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMProfile
metadata:
  name: qwen-qwen3-32b-mi300x-fp8-latency
  namespace: ml-team
spec:
  aimId: qwen/qwen3-32b
  modelId: qwen/qwen3-32b-fp8
  image: amdenterpriseai/aim-qwen-qwen3-32b:0.8.5
  acceleratorModel: MI300X
  acceleratorType: gpu
  acceleratorCount: 1
  precision: fp8
  metric: latency
  engine: vllm
  modelSources:
    - modelId: qwen/qwen3-32b-fp8
      sourceUri: hf://qwen/qwen3-32b-fp8
  caching:
    enabled: true
```

### Direct `AIMArtifact` (kserve downloader, XET disabled)

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMArtifact
metadata:
  name: kserve-smollm2-135m
  namespace: ml-team
spec:
  modelDownloadImage: kserve/storage-initializer:v0.20.0
  env:
    - name: HF_HUB_DISABLE_XET
      value: "1"
  sourceUri: hf://HuggingFaceTB/SmolLM2-135M
  size: 500M
  storageClassName: rwx-nfs
```

## Download protocol strategy

`AIMArtifact` downloads from HuggingFace support multiple protocols with automatic fallback. The operator tries each protocol in a configurable sequence, cleaning incomplete files between attempts. The motivation: some models require XET for parts of the download, but XET struggles with network instability in certain environments. A mixed-protocol fallback chain is the default to keep downloads robust.

### Supported protocols

| Protocol | Description |
|---|---|
| `XET` | HuggingFace content-addressable chunk protocol. Default in `huggingface_hub >= 0.32`. Efficient for large files with deduplication. |
| `HF_TRANSFER` | Rust-based parallel HTTP downloader (deprecated upstream in favour of XET). |
| `HTTP` | Plain HTTP range requests. Most compatible, no extra dependencies. |

### Configuration

Controlled by the `AIM_DOWNLOADER_PROTOCOL` environment variable — a comma-separated sequence of protocols to try in order.

**Default**: `XET,HF_TRANSFER`

Overrides apply at three layers (highest precedence first):

1. **Per-artifact** via `AIMArtifact.spec.env`. An AIMService or AIMProfile sets it through `spec.caching.env`.
2. **Per-namespace** via `AIMRuntimeConfig.spec.caching.env`.
3. **Cluster-wide** via `AIMClusterRuntimeConfig.spec.caching.env`.

The runtime config `spec.env` doesn't reach download Jobs. See [Download Job env](runtime-config.md#download-job-env) for the full order.

#### Example: override per artifact

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMArtifact
metadata:
  name: my-model
spec:
  sourceUri: hf://Qwen/Qwen3-32B
  env:
    - name: AIM_DOWNLOADER_PROTOCOL
      value: "HTTP"
```

#### Example: cluster-wide default

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  caching:
    env:
      - name: AIM_DOWNLOADER_PROTOCOL
        value: "XET,XET,HTTP"
```

### Observing download status

During downloads, `status.download` on the artifact is updated by the downloader pod with attempt metadata:

```yaml
status:
  download:
    protocol: HTTP
    attempt: 2
    totalAttempts: 3
    protocolSequence: "XET,XET,HTTP"
    message: Complete
```

```bash
kubectl get aimart -o wide
kubectl get aimart my-model -o yaml
```

### How protocol switching works

1. The downloader iterates through the protocol sequence left to right.
2. For each protocol, the appropriate HuggingFace environment variables are set (`HF_HUB_DISABLE_XET`, `HF_HUB_ENABLE_HF_TRANSFER`).
3. If a protocol fails, any `.incomplete` files are cleaned before switching to the next protocol.
4. Already-completed files are skipped regardless of protocol (metadata-based).
5. If all protocols are exhausted, the Job fails and Kubernetes retries via `backoffLimit`.

## Download verification

After each download, AIM Engine performs a two-stage verification:

1. **File presence check** — the downloader independently queries HuggingFace for the expected file list (honouring any download filters), then verifies every expected file exists on disk. Each verified file is explicitly `fsync`ed so it's been written to underlying storage — particularly important on network filesystems. Missing files fail the Job and trigger a retry.
2. **Integrity verification** — `hf cache verify` validates checksums against HuggingFace metadata. On failure, the local metadata cache is cleared by default so the retry performs a full fresh download rather than skipping files based on stale metadata.

Set `AIM_KEEP_METADATA_ON_FAILURE` to preserve the metadata cache on failure for debugging. See [Environment Variables](../reference/environment-variables.md).

## Download Job resources

By default, the container of the model download Job has these CPU and memory values:

| | CPU | Memory |
|---|---|---|
| Requests | `500m` | `1Gi` |
| Limits | none | none |

The default has no CPU limit, because a CPU limit throttles the download also when the node has free CPU.

The default has no memory limit, because the page cache of the files that the downloader writes counts toward the memory limit of the container. On filesystems without per-container writeback throttling, such as NFS (which also backs Longhorn `ReadWriteMany` volumes), the kernel limits data that is not yet written to storage only for the whole node. When the download is faster than the NFS server stores the data, that data fills the page cache, the kernel cannot free it until the server has stored it, and the container can reach its memory limit and be `OOMKilled`. On such volumes, a memory limit is only safe if it is larger than the model plus a few Gi for the downloader itself. Local `ext4` or `xfs` volumes and Longhorn `ReadWriteOnce` volumes throttle writes per container, so a memory limit works there.

Without a memory limit, the page cache of a download can grow far above its `1Gi` request. Under node memory pressure, the kubelet then evicts the download Pod before Pods that stay within their requests, and each eviction counts toward the retries of the download Job. On nodes that write to NFS-backed volumes, cluster administrators can set the node sysctls `vm.dirty_background_bytes` and `vm.dirty_bytes` (for example `1Gi` and `4Gi`) so that the kernel throttles writers to the speed of the storage. A modest memory limit is then safe as well. These sysctls apply to every workload on the node.

A namespace `LimitRange` with a default limit (`default.cpu` or `default.memory`, or the `max` value when the default is not set) adds that limit to the container. Kubernetes has no value that means "no limit" and overrides this default. When the default limit is lower than the request (`500m` CPU or `1Gi` memory), the API server refuses the Pod, and the download Job shows the refusal in its events (`kubectl describe job`).

To change the values, set `spec.artifact.downloadJobResources` in an `AIMClusterRuntimeConfig` or a namespace `AIMRuntimeConfig`. The value replaces the default as a whole, and the value of a namespace runtime config replaces the value of the cluster runtime config as a whole. With the Helm chart, set it in `clusterRuntimeConfig.spec`.

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  artifact:
    downloadJobResources:
      requests:
        cpu: "1"
        memory: 2Gi
```

A namespace `LimitRange` adds its default for each request or limit that the container does not set, and the API server refuses the Pod when such a default limit is lower than a request. For example, with `requests.cpu: "1"` and no CPU limit, a `LimitRange` with a default CPU limit of `500m` makes the API server refuse the Pod. With `requests.memory: 2Gi`, a default memory limit below `2Gi` does the same. To give the download more than the default limit of the `LimitRange`, set the limit in `downloadJobResources`, or raise the default. The `max` values of a `LimitRange` and a `ResourceQuota` in the namespace also apply to these values.

Some namespaces refuse Pods that set no limit: a `ResourceQuota` on `limits.cpu` or `limits.memory`, or a `LimitRange` with `maxLimitRequestRatio` or a `type: Pod` `max`, when no `LimitRange` default fills in the limit. Policy engines such as Kyverno or Gatekeeper can also require limits; their refusal shows the webhook name in the Job events. In such a namespace, set `limits` in `downloadJobResources`. On NFS-backed volumes, set `limits.memory` larger than the largest model plus a few Gi, as described above.

An empty value (`downloadJobResources: {}`) sets no resources. The namespace `LimitRange`, if there is one, then decides.

A download Job keeps the resources that it was created with. To give new values to a Job that has not completed, delete the Job, and AIM Engine creates it again. The size check and adapter Jobs do not use these values.

## Troubleshooting

### Service stuck at `ProfileCacheReady=False / CachesNotReady`

One or more artifacts are still downloading or have failed. Drill down:

```bash
kubectl get aimprofilecache -l aim.eai.amd.com/service.name=<service-name> -n <namespace>
kubectl get aimprofilecache <cache-name> -n <namespace> -o jsonpath='{.status.artifacts}'
kubectl get aimartifact <name> -n <namespace> -o jsonpath='{.status.download}' | jq
```

The `aim.eai.amd.com/service.name` label is only on caches the service created. A Shared cache it reuses is listed by `kubectl get aimprofilecache -n <namespace>` under its profile.

Common causes:

- Registry authentication missing or invalid → check the artifact `spec.env`, the runtime config `spec.caching.env` and any referenced secrets. A credential added after the failure may not reach the artifact; see [A download keeps failing after you add a credential](../admin/troubleshooting.md#a-download-keeps-failing-after-you-add-a-credential).
- Download size exceeds the artifact's declared `spec.size` → adjust.
- Network instability → the protocol fallback chain should handle it; check `status.download.protocolSequence`.
- The download Pod is `OOMKilled`, or the API server refuses it (see the Job events) → see [Download Job resources](#download-job-resources).

### Storage quota blocks a new artifact

```bash
kubectl get aimartifact <name> -o jsonpath='{.status.conditions[?(@.type=="Ready")]}' | jq
```

A reason of `StorageQuotaExceeded` means no evictable artifacts could free enough space. Free space by deleting unused artifacts, raising the quota, or lowering retention priorities so existing artifacts become evictable.

### Cache stuck `NotAvailable / ProfileNotFound`

The profile the cache references has been deleted. If the service is also gone, delete the cache manually; otherwise check why the profile isn't reconciling.

## Related documentation

- [Profiles](profiles.md) — Self-contained runtime configurations (v1alpha2)
- [Services](services.md) — How `AIMService` triggers caching
- [Deploying Services](../guides/deploying-services.md) — Service-level caching configuration
- [Runtime Configuration](runtime-config.md) — Cluster-wide downloader defaults
- [Storage Configuration](../admin/storage-configuration.md) — Storage classes, quotas, PVC sizing
