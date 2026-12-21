# Runtime Configuration

Runtime configurations provide storage defaults, routing parameters,
scale-from-zero activation queries, environment variables, additional CA
trust, the aim-base registry, and label-propagation rules that apply to AIM
workloads. They're optional — workloads run without them — but most production
deployments set at least a cluster-scoped `default`.

## Resources

| Resource | Scope | Typical contents |
|---|---|---|
| `AIMClusterRuntimeConfig` | Cluster | Non-secret defaults shared across all namespaces |
| `AIMRuntimeConfig` | Namespace | Namespace overrides, registry credentials, additional trust, routing policy |

Both resources are `aim.eai.amd.com/v1alpha2`. Services, models, profile
caches, and artifacts that expose `runtimeConfigName` use the same resolution
rules. Profiles do not expose that field; a profile-owned shared cache
resolves the `default` RuntimeConfig.

## Resolution algorithm

When a workload references `runtimeConfigName: my-config`:

1. The controller looks for `AIMRuntimeConfig` named `my-config` in the workload's namespace.
2. If found, it also looks for `AIMClusterRuntimeConfig` with the same name. If both exist, they are **merged** — namespace values override cluster values field-by-field.
3. If no namespace config exists, the controller falls back to the cluster config alone.
4. The resolved configuration is published in `status.resolvedRuntimeConfig`.

When `runtimeConfigName` is omitted, the controller resolves a config named `default`. If `default` doesn't exist, **no error is raised** and reconciliation continues without runtime-config overrides. By contrast, an explicitly-referenced name that doesn't exist is a hard error.

### Inline runtime config on AIMService

`AIMService` accepts an inline `runtimeConfig` block on its spec. Inline values take precedence over any referenced runtime config:

```
inline (spec.runtimeConfig)  >  namespace AIMRuntimeConfig  >  cluster AIMClusterRuntimeConfig  >  operator defaults
```

This lets a service override one or two fields without copying the whole config.

## Status tracking

The resolved runtime config is published in `status.resolvedRuntimeConfig` with a typed reference:

```yaml
status:
  resolvedRuntimeConfig:
    kind: AIMRuntimeConfig
    name: default
    namespace: ml-team
    scope: Namespace
    uid: abc123-def456-...
```

For cluster-scope resolutions:

```yaml
status:
  resolvedRuntimeConfig:
    kind: AIMClusterRuntimeConfig
    name: default
    namespace: ""
    scope: Cluster
    uid: xyz123-uvw123-...
```

Only one reference is present — namespace or cluster, never both. When the two are merged, `scope: Namespace` and the namespace ref is recorded (it's the more specific source).

## Resources that consume runtime config

| Resource | Consumes runtime config |
|---|---|
| `AIMService` | Yes (resolved per service) |
| `AIMModel` / `AIMClusterModel` | Yes (used by discovery Job) |
| `AIMProfile` | Indirectly: profile-owned caching creates a cache that resolves `default` |
| `AIMClusterProfile` | No |
| `AIMProfileCache` | Yes (download env from `spec.caching.env`, storage defaults) |
| `AIMArtifact` | Yes (download env from `spec.caching.env`) |

Each consuming resource independently resolves its RuntimeConfig and publishes
the result. A named RuntimeConfig selected by an `AIMService` does not retarget
a shared cache already owned by an `AIMProfile`; use `default` for policy that
must apply to both.

## aim-base registry for derived images

When a derivation replaces a model's weights (a fine-tuned model, a profile set
with `overrides.modelSources`, or an `AIMService` with
`profileOverrides.modelSources`), the derived profile deploys the clean aim-base
runtime recorded in the source image's `AIM_BASE_IMAGE_REF` instead of the
model-optimized image. AIM Engine keeps the image name and tag from that
reference and takes the registry and org from the source model image, so a
mirror that hosts both the model images and aim-base needs no configuration.

Set `spec.baseImageRegistry` when aim-base lives somewhere other than the model
images. The value is a registry and org, without a tag:

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  baseImageRegistry: registry.example.com/amdenterpriseai
```

| `AIM_BASE_IMAGE_REF` | Source model image | `baseImageRegistry` | Deployed image |
|---|---|---|---|
| `build.example.com/aim/aim-base:0.13.1` | `docker.io/amdenterpriseai/aim-qwen-qwen3-32b:0.13.0` | unset | `docker.io/amdenterpriseai/aim-base:0.13.1` |
| `build.example.com/aim/aim-base:0.13.1` | `registry.example.com/mirror/aim-qwen-qwen3-32b:0.13.0` | unset | `registry.example.com/mirror/aim-base:0.13.1` |
| `build.example.com/aim/aim-base:0.13.1` | `registry.example.com/models/aim-qwen-qwen3-32b:0.13.0` | `registry.example.com/runtimes` | `registry.example.com/runtimes/aim-base:0.13.1` |
| `build.example.com/aim/aim-base:2026.11.0-rc11` | `docker.io/amdenterpriseai/aim-gemma4:2026.11.0-rc1` | unset | `docker.io/amdenterpriseai/aim-base:2026.11` |
| `docker.io/amdenterpriseai/aim-instinct-base:1.2.0-vllm0.6.3` | `registry.example.com/mirror/aim-instinct-qwen-qwen3-32b:1.2.0` | unset | `registry.example.com/mirror/aim-instinct-base:1.2.0-vllm0.6.3` |

Tags and digests are kept exactly, with one exception for the `MAJOR.MINOR`
aim-base scheme: a pre-release tag ending in `-rcN`, `-prN-rcN`, or
`-preview`, such as `2026.11.0-rc11`, is replaced by its `MAJOR.MINOR` rolling
tag, because model builds record pre-release aim-base tags that are not
published. Tags that name the engine, such as `1.2.0-vllm0.6.3` or
`1.3.0-vllm0.6.4-pr1590-rc3`, have no rolling tag and are always kept.
`spec.baseImageRef` and `status.baseImage` keep the recorded reference either
way, so the substitution stays visible.

The RuntimeConfig that supplies `baseImageRegistry` depends on the derivation
owner:

| Path | RuntimeConfig used |
|---|---|
| `AIMProfileSet`, `AIMClusterProfileSet`, and v1alpha2 `AIMModel.spec.profiles.derivedFrom` | Merged `default` configuration for the applicable scope |
| v1alpha2 `AIMService.spec.profileOverrides` | The RuntimeConfig selected by that service |

A namespace `baseImageRegistry` replaces the cluster value. A named
configuration does not inherit `default`, so set `baseImageRegistry` on each
named configuration that needs it; without it, the source model image's
registry is used. Explicit derivation image overrides are used as given.

If an image does not contain `AIM_BASE_IMAGE_REF`, derivation reports a
controlled resolution error and retains existing managed profiles rather than
guessing a runtime image. Hand-authored deployable profiles can supply the same
lineage explicitly with `spec.baseImageRef`.

## Additional CA trust

`spec.additionalCABundleRef` selects namespace-local PEM certificates to append
to the public roots used by inference, artifact download, size-check, and
adapter staging workloads. AIM Engine adds the trust init container only when
the referenced ConfigMap and key are present during reconciliation. A missing
bundle is skipped, so the workload continues with public roots. The projection
does not add or change a pod-level `fsGroup`.

CA contents are a workload-creation snapshot. AIM Engine reads administrator
CA ConfigMaps directly from the API server, but does not cache or watch them
and does not replace workloads when their contents change. Recreate affected
inference pods or unfinished transfer/staging Jobs after rotating a CA.

Profile-owned caches resolve `default`, so namespace-wide private endpoint
trust should normally be configured on `AIMRuntimeConfig/default` (or
`AIMClusterRuntimeConfig/default` with the referenced ConfigMap copied into
each workload namespace). See
[Private Registries](../guides/private-registries.md#self-hosted-hugging-face-mirrors)
for configuration, image requirements, snapshot behavior, and discovery
limitations.

## Model profile-generation fallbacks

`spec.model.profileGeneration.fallbacks` defines generic serving runtimes for
v1alpha2 models declared with `spec.modelId`. The Helm chart installs a
chart-managed `AIMClusterRuntimeConfig/default` with the NVIDIA vLLM fallback
shown below, so NVIDIA model-ID onboarding works after a default install.
Set `clusterRuntimeConfig.enable=false` when the cluster already has a
platform-managed config named `default`, or override
`clusterRuntimeConfig.spec.model.profileGeneration.fallbacks` to enforce a
different runtime policy.

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  model:
    profileGeneration:
      fallbacks:
        - name: nvidia-vllm
          priority: 10
          type: unoptimized       # default; see "Optimization tier" below
          autoSelectionPolicy: any
          match:
            acceleratorVendor: nvidia
            acceleratorType: gpu
          runtime:
            image: vllm/vllm-openai:v0.17.1-cu130
            engine: vllm
            engineArgs:
              max-model-len: 8192
              gpu-memory-utilization: 0.9
```

Each matching fallback creates a self-contained `AIMProfile` or
`AIMClusterProfile`. Multiple fallbacks may match; the controller generates all
of them and selects one primary by current hardware availability, priority,
hardware-match specificity, then fallback name. Profiles are first created only
while matching hardware exists. Once created, they are retained if that hardware
temporarily disappears and become unavailable instead of being deleted.

Namespace and cluster fallback lists merge by `name`. A namespace fallback
replaces the complete same-named cluster entry, adds namespace-only entries,
and preserves unrelated cluster entries.

The runtime template may set `engineArgs`, `engineEnv`, `containerEnv`,
`resources`, `imagePullSecrets`, and `serviceAccountName`. Model caching remains
an AIMService/artifact concern and is not configured on the fallback.

The chart default deliberately omits CPU and memory requests. The generated
profile still requests the model's accelerator count (one `nvidia.com/gpu` by
default), while platform operators remain free to add host-resource requests
appropriate for their nodes and model sizes.

### Optimization tier and auto-selection policy

A fallback is cluster policy — a generic runtime for a class of hardware, not a
configuration tuned for any particular model. Generated profiles therefore
default to `type: unoptimized`, which is **below** the AIMService selection
floor (`minimumType` defaults to `optimized`).

`autoSelectionPolicy` controls which optimization tiers may participate in
automatic selection when a service leaves `minimumType` implicit:

```yaml
        - name: nvidia-vllm
          type: unoptimized
          autoSelectionPolicy: any
```

The default policy is `optimized`, which applies the implicit
`minimumType: optimized` floor. With `any`, the generated profile is considered
in a second pass only when:

- the service did not explicitly set `spec.profile.selector.minimumType`, and
- no namespace or cluster profile matched the optimized selection pass.

An explicitly authored `minimumType` always wins. For example,
`minimumType: optimized` prevents a lower-tier `any` profile from being
selected,
while `minimumType: unoptimized` directly admits all profiles at that tier or
better without requiring `autoSelectionPolicy: any`.

The chart-provided NVIDIA runtime uses `type: unoptimized` with
`autoSelectionPolicy: any`. This preserves the runtime's honest optimization
tier while making model-ID onboarding work without per-service selector
configuration. AMD preview and unoptimized profiles remain protected by the
default `optimized` policy unless their publisher or platform operator
explicitly opts them into any-tier auto-selection.

### Hardware shape

The fallback declares which hardware *class* it serves; it does not declare how
many devices a model needs. That is per-model and lives on
`AIM(Cluster)Model.spec.accelerator`:

```yaml
# AIMModel
spec:
  modelId: Qwen/Qwen3.5-0.8B
  accelerator:
    count: 4              # default 1
    vendor: nvidia        # optional; narrows which fallbacks apply
    model: H100           # optional; narrows further, and is stamped on the profile
    partitioningMode: unpartitioned
```

`count` sets the generated profile's `acceleratorCount`, which drives both the
device resource request and the engine's tensor-parallel size. A fallback
applies when each axis the model requests is either unconstrained on the
fallback's `match` or equal to it; axes the model leaves empty inherit the
matched fallback's value.

The same block is available on `AIMClusterModelSource.spec.models[]` so declared
models can carry their hardware shape.

## Storage defaults

The most common reason to apply a runtime config: pin the storage class used for cache PVCs.

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  defaultStorageClassName: fast-nvme
```

Override per namespace:

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMRuntimeConfig
metadata:
  name: default
  namespace: ml-team
spec:
  defaultStorageClassName: team-ssd
```

Profiles, caches, and artifacts pick this up unless they set `spec.storageClassName` directly.

## Routing defaults

`spec.routing` carries default routing parameters that `AIMService` inherits when its own `spec.routing` is unset (or partially set).

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMRuntimeConfig
metadata:
  name: default
  namespace: ml-team
spec:
  routing:
    enabled: true
    gatewayRef:
      name: inference-gateway
      namespace: gateways
    pathTemplate: "/{.metadata.namespace}/{.metadata.labels['team']}"
```

### Path templates

The runtime config (and any service) can supply an HTTP path template. The template is rendered against the `AIMService` object using JSONPath expressions.

#### Syntax

```yaml
spec:
  routing:
    pathTemplate: "/{.metadata.namespace}/{.metadata.labels['team']}/{.metadata.name}"
```

#### Rendering

1. **Evaluation** — each placeholder is evaluated with JSONPath against the service object.
2. **Validation** — missing fields, invalid expressions, or multi-value results fail the render.
3. **Normalisation** — each path segment is lowercased, RFC 3986 URL-encoded, and consecutive slashes are collapsed.
4. **Length check** — the final path must be ≤ 200 characters.
5. **Trailing slash** — removed.

A path that exceeds 200 characters, contains invalid JSONPath, or references missing labels/fields degrades the service with reason `PathTemplateInvalid` and skips `HTTPRoute` creation. The `InferenceService` remains intact.

#### Precedence

```
AIMService.spec.routing.pathTemplate  >  Runtime config spec.routing.pathTemplate  >  Default "/<namespace>/<service-uid>"
```

#### Example

Runtime config:

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMRuntimeConfig
metadata:
  name: default
  namespace: ml-team
spec:
  routing:
    enabled: true
    gatewayRef:
      name: inference-gateway
      namespace: gateways
    pathTemplate: "/ml/{.metadata.namespace}/{.metadata.labels['project']}"
```

Service that inherits it (v1alpha2):

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMService
metadata:
  name: qwen-chat
  namespace: ml-team
  labels:
    project: conversational-ai
spec:
  model:
    name: qwen-qwen3-32b
```

Rendered path: `/ml/ml-team/conversational-ai`.

Service overriding the template:

```yaml
spec:
  model:
    name: qwen-qwen3-32b
  routing:
    pathTemplate: "/custom/{.metadata.name}"
```

Rendered path: `/custom/qwen-chat` — the runtime config template is ignored.

## Scale-from-zero activation query

`spec.scaleFromZero.activationMetricQueryTemplate` overrides the metric query
used by the synthetic KEDA trigger that wakes a service from zero replicas. A
cluster-scoped config named `default` supplies the query to every AIMService
that does not select a different `runtimeConfigName`:

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  scaleFromZero:
    activationMetricQueryTemplate: >-
      sum(gateway_requests{namespace="${namespace}",route="${httpRouteName}"})
```

Resolution follows the normal RuntimeConfig hierarchy:

```
AIMService.spec.scaleFromZero  >  namespace AIMRuntimeConfig  >  cluster AIMClusterRuntimeConfig  >  provider default
```

The available placeholders are `${namespace}`, `${serviceName}`,
`${httpRouteName}`, and `${predictorDeployment}`. Unknown placeholders make the
AIMService configuration invalid. The external collector must expose metrics
with the query's expected names and labels and must emit delta values rather
than cumulative counter totals, because the activation trigger uses a fixed
`operationOverTime=avg`.

## Accelerator allocation

:::{admonition} Experimental
:class: note

GPU allocation through DRA is experimental. The ServingRuntime that DRA services get may change in later releases, and such a change restarts the pods of DRA services once when the operator is upgraded. A change to the device selector of their ResourceClaimTemplate applies only to services created after the upgrade, and to services whose device request changes. Other services keep their template, also for new and replacement pods. Services that use the device plugin are not affected.
:::

`spec.acceleratorAllocation.mode` selects how the inference pods of AIMServices request GPUs:

- **`Auto`** (the default) uses the device plugin when a device-plugin node has the profile's GPUs, and DRA when only nodes with the AMD GPU DRA driver have them, such as nodes with more than one GPU model. With a `spec.resources` override, the nodes that fit the service's resources decide. A service that already runs keeps its mode while that mode has nodes, so adding DRA nodes never moves it. It moves to the other mode only when its own mode has had no node for two minutes, none of its pods still holds GPUs through its own mode, and the other mode has a node; or when it moves to another profile. The two minutes ride out a device plugin or DRA driver restart, during which a node briefly reports no GPUs, so a service scaled to zero doesn't move for good. While its own mode has no node, the service shows `status: Pending` with `Ready=False` and reason `NoNodesForAllocation`; pods that still hold GPUs keep serving, and the message says when the service moves. Spec changes such as `replicas` wait until the service moves, because new pods would have no node or could get the GPUs the old pods hold. `Auto` decides per profile. A service that selects its profile through `spec.model` or `spec.profile.selector` gets the best-ranked profile that has nodes for the mode it would get with that profile. A profile that only DRA nodes have can therefore win over a lower-ranked one with device-plugin nodes, and then the service uses DRA. To keep such a service on the device plugin, set the mode to `DevicePlugin`.
- **`DRA`** requests the GPUs through a ResourceClaim for the AMD GPU DRA driver. It needs a service served as an InferenceService, with an AMD GPU profile that sets an accelerator vendor, model or count.
- **`DevicePlugin`** requests them as `amd.com/gpu` (or `nvidia.com/gpu`).

A GPU profile that sets no accelerator vendor, model or count gets no mode: its pods request what its `resources` say, as on a cluster without DRA.

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  acceleratorAllocation:
    mode: Auto
```

The mode follows the normal hierarchy:

```
AIMService.spec.acceleratorAllocation  >  namespace AIMRuntimeConfig  >  cluster AIMClusterRuntimeConfig  >  Auto
```

`status.acceleratorAllocation` on the AIMService reports the mode decided for it. Pods of the previous mode can still run while the InferenceService rolls out, or while no node has the decided mode. A service that selects its profile through `spec.model` or `spec.profile.selector` skips profiles that are Ready but have no node for the mode it would get with them, unless no candidate has one. With `Auto`, a service that can't use DRA, such as an LLMInferenceService, skips profiles that only DRA nodes have. When the mode has no matching node, the service reports `NoNodesForAllocation` and names the mode that has nodes, if the service can use it.

A DRA service gets a ResourceClaimTemplate in its namespace, owned by the service. It requests `acceleratorCount` devices of one GPU model from the `gpu.amd.com` DeviceClass that the AMD GPU DRA driver installs. The devices are selected by the profile's model, by PCI device ID, and by its partitioning mode, the same way profiles match DRA nodes (see [Profiles](profiles.md#nodes-with-dra-gpus)). Its InferenceService references a variant of the profile's ServingRuntime without the `amd.com/gpu` request and node affinity, because the claim decides where the pod runs. When the device request changes, for example with the profile's `acceleratorCount`, the service gets a new template and a new variant of the ServingRuntime, and its pods roll out once onto both. The old template is deleted once the rollout has finished; the variant of the earlier request stays until the profile is deleted.

:::{admonition} One allocator per GPU
:class: warning

The device plugin and the AMD GPU DRA driver don't see the GPUs the other has handed out. On a node where both run, a DRA pod can get a GPU that a device-plugin pod still uses, and its model server then fails to start for lack of GPU memory. Before the DRA driver takes over a node's GPUs, move the GPU pods off the node, for example with `kubectl drain`, and stop the device plugin there. When `Auto` moves a service between modes, AIM Engine waits only for that service's own pods. A service with an explicit `DRA` mode, an added replica, or a service whose own pods have stopped can still get a GPU that another service's pod uses, so drain the node even when every service uses `Auto`.
:::

DRA pods don't request `amd.com/gpu`, so the `ExtendedResourceToleration` admission plugin doesn't add its toleration to them. AIM Engine adds the same toleration (`amd.com/gpu`, `Exists`, `NoSchedule`) to DRA pods itself. Set any other taints they need to tolerate in `spec.tolerations`.

:::{admonition} Quotas and dashboards
:class: warning

GPUs allocated through DRA are not `amd.com/gpu` requests, so dashboards or chargeback built on `amd.com/gpu` requests do not see them. Kubernetes charges DRA claims to quota on the DeviceClass (`gpu.amd.com.deviceclass.resource.k8s.io/devices`), and to a namespace `ResourceQuota` on `requests.amd.com/gpu` only while the DeviceClass maps `amd.com/gpu` (`extendedResourceName: amd.com/gpu`). Without the mapping, quota on the DeviceClass is the only way to limit DRA devices. The allocation mode is not a limit: a namespace `AIMRuntimeConfig` takes precedence over the cluster runtime config, and an AIMService's own mode over both, so `DevicePlugin` in the cluster runtime config doesn't stop a namespace from using DRA. See [Security](../admin/security.md).
:::

AIMServices served as an LLMInferenceService (`spec.servingAPI: LLMInferenceService`), services with NVIDIA profiles, and services that request `amd.com/gpu` in `spec.resources` request GPUs through the device plugin in `Auto` mode, and also when a runtime config sets `DRA`, because a runtime config's mode applies to many services. Setting `DRA` on such a service itself makes it `Failed`, with `ProfileConfigReady=False` and reason `AcceleratorAllocationUnsupported`.

## Tolerations

`spec.tolerations` adds tolerations to the pods of AIMService inference workloads and to the Jobs that prepare a model, so they can be scheduled onto tainted nodes, such as GPU nodes reserved for inference:

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  tolerations:
    - key: amd.com/gpu
      operator: Exists
      effect: NoSchedule
```

Each level replaces the list of the level below it as a whole; lists are not merged:

```
AIMService.spec.tolerations  >  namespace AIMRuntimeConfig  >  cluster AIMClusterRuntimeConfig
```

An empty list (`tolerations: []`) removes the inherited tolerations: on an AIMService it removes the runtime config's for that service, and on a namespace AIMRuntimeConfig it removes the cluster config's for that namespace. Clusters that enable the `ExtendedResourceToleration` admission plugin already give pods requesting `amd.com/gpu` or `nvidia.com/gpu` a toleration for a taint with that key, whatever this field says.

The size check, download and discovery Jobs use the runtime config's list. One of these Jobs can serve several services, so an AIMService's list does not apply to them. The adapter staging Jobs use the same list as the service's inference pods, because they write to the adapter disk that the inference pods mount. If no node without the taint can run these Jobs, for example when all nodes are GPU nodes or the cache uses node-local storage, the model starts only when the runtime config tolerates the taint.

A Job keeps the tolerations that it was created with. After you change the list, delete a `Pending` Job, and AIM Engine creates it again with the new list.

Changing a runtime config's list restarts the inference pods of every service that inherits it, even when no pod would move to another node: the tolerations are part of each predictor's pod template, and a Deployment replaces its pods whenever that template changes. Services with their own `spec.tolerations` are not affected. If the rollout starts new pods before it stops the old ones, GPU services need free GPUs to complete it.

For a service with `servingAPI: LLMInferenceService`, AIM Engine sets the list on the `LLMInferenceService`. It replaces the tolerations of the configs in `spec.llmInferenceService.baseRefs`.

## Security contexts

`spec.podSecurityContext` sets the Pod security context of AIMService inference pods. `spec.securityContext` sets the security context of their inference container, `kserve-container`. If no level sets a value, AIM Engine does not set a security context, and the pods run as the image and the cluster defaults specify.

Each level replaces the value of the level below it as a whole. The fields of the two values are not merged:

```
AIMService.spec  >  namespace AIMRuntimeConfig  >  cluster AIMClusterRuntimeConfig
```

An empty object (`{}`) also replaces the inherited value. For example, `securityContext: {}` on an AIMService removes the runtime config's container security context for that service. The two fields are independent: a service can set `podSecurityContext` and inherit `securityContext`.

These fields apply only to the inference pods. They do not apply to the Jobs that prepare a model or stage adapters.

For a service with `servingAPI: LLMInferenceService`, the inference container is `main`, and KServe merges the two values field by field over its base template and the profile's projected config, instead of replacing them. The base template already sets a restricted container security context, apart from `runAsNonRoot: false`, which the projected config sets because AIM images run as root by default. When the Pod value sets `runAsNonRoot` and the container value doesn't, AIM Engine repeats the Pod value on `main`. See [Restricted Pod Security](../guides/restricted-pod-security.md#llminferenceservice-served-services).

AIM Engine refuses the values in these fields that the Pod Security Standard `baseline` forbids. The API server refuses an AIMService, AIMRuntimeConfig or AIMClusterRuntimeConfig that has one of these values:

- `podSecurityContext.sysctls` with an entry. AIM Engine refuses all sysctls, also those that `baseline` allows.
- `securityContext.privileged: true`.
- `securityContext.capabilities.add` with an entry. AIM Engine refuses all added capabilities, also those that `baseline` allows.
- `securityContext.procMount` with a value other than `Default`.
- In both fields:
  - `seccompProfile.type` or `appArmorProfile.type` with a value other than `RuntimeDefault` or `Localhost`.
  - `windowsOptions.hostProcess: true`.
  - `seLinuxOptions.type` with a value other than empty, `container_t`, `container_init_t`, `container_kvm_t` or `container_engine_t`.
  - `seLinuxOptions.user` or `seLinuxOptions.role` with a value.

For what these rules do not prevent, see the [warning in Team RBAC](../admin/security.md#team-rbac-security-contexts).

Changing a runtime config's security context restarts the inference pods of every service that inherits it, because the security contexts are part of each predictor's pod template. Services that set their own value are not affected.

To run inference pods in a namespace that enforces Pod Security `restricted`, see [Restricted Pod Security](../guides/restricted-pod-security.md).

## Pod metrics collector

A service that autoscales on `spec.autoScaling.metrics` gets an OpenTelemetry collector sidecar, `otc-container`, that sends its pod metrics to KEDA. `spec.podMetricsCollector.provider` selects who creates the collector of an InferenceService predictor:

- `KServe` (default): KServe creates the collector from the `opentelemetryCollector` settings of its `inferenceservice-config`. The sidecar has no container security context, so Pod Security `restricted` refuses the predictor pods.
- `AIMEngine`: AIM Engine creates the collector. The sidecar drops all capabilities and disallows privilege escalation, and takes the non-root user and the seccomp profile from the Pod security context. It scrapes every `5s`, requests `200m` CPU and `512Mi` memory, is limited to `1` CPU and `2Gi` memory, and sends the metrics to the Helm value `scaleFromZero.receiverEndpoint`. It requires the OpenTelemetry Operator.

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMRuntimeConfig
metadata:
  name: default
  namespace: my-models
spec:
  podMetricsCollector:
    provider: AIMEngine
```

A set provider overrides the level below it:

```
AIMService.spec  >  namespace AIMRuntimeConfig  >  cluster AIMClusterRuntimeConfig
```

To change the default of the whole cluster, set it in the chart's `AIMClusterRuntimeConfig` with the Helm value `clusterRuntimeConfig.spec.podMetricsCollector.provider`.

Changing the provider of a running service hands its collector over without restarting its pods; see [Metrics collector for autoscaled services](../admin/upgrading.md#metrics-collector-for-autoscaled-services). LLMInferenceService-served services always use `AIMEngine`, because KServe creates no collector for them.

## Environment variable overrides

A runtime config has two env fields, one for each kind of workload:

- `spec.env` sets defaults for the inference containers of the AIMServices that use the runtime config. It doesn't reach download Jobs.
- `spec.caching.env` sets defaults for the download Jobs: model download, size check, adapter download and adapter subtree sync. It doesn't reach inference containers. Download credentials such as `HF_TOKEN` and downloader settings such as `AIM_DOWNLOADER_PROTOCOL` go here.

A setting that both need, such as a proxy, goes in both fields. In both fields the namespace `AIMRuntimeConfig` value wins over the `AIMClusterRuntimeConfig` value for the same name, and names that only the cluster config sets are kept.

`spec.caching.env` is not the same as `spec.artifactCache.env`. That field belongs to the removed embedded S3 cache: it is deprecated and AIM Engine ignores it.

An `AIMService` has the same split: its `spec.env` is for its inference container and its `spec.caching.env` for its download Jobs. To decide which field to use, see [Choosing where to set a variable](../reference/environment-variables.md#choosing-where-to-set-a-variable).

### Inference container env

The env of an inference container has two levels.

**Engine process.** For a profile that runs the AIM runtime, the AIM runtime applies the AIMProfile `engineEnv`, including `spec.profileOverrides.engineEnv`, over the pod env before it starts the engine. An `engineEnv` value therefore wins over every value in the list below. A direct NVIDIA vLLM profile (an NVIDIA profile with `engine: vllm`, see [Generic NVIDIA vLLM profiles](profiles.md#generic-nvidia-vllm-profiles)) has no AIM runtime: AIM Engine sets its `engineEnv` as container env on the KServe ServingRuntime, and those names are operator-owned.

**Pod env**, highest first:

1. Env that AIM Engine adds to the InferenceService last: the CA trust env, the `AIM_ADAPTER_*` env of a service with adapters and, with a Dedicated cache, the AIM framework and cache env.
2. Operator-owned names. For every profile these are `AIM_PROFILE_ID`, `AIM_ENGINE`, `AIM_ID`, `AIM_MODEL_ID` and `AIM_CACHE_PATH`. For a direct NVIDIA vLLM profile they also include `AIM_VLLM_MODEL`, `HF_HUB_OFFLINE`, `TRANSFORMERS_OFFLINE` and the names in its `engineEnv`. AIM Engine ignores these names in the AIMService `spec.env` and the runtime config `spec.env`, also where it leaves one unset, such as `AIM_MODEL_ID` for a profile without `modelSources`. The values it sets win over the profile `containerEnv`.
3. The AIMService `spec.env`.
4. The AIMProfile `containerEnv`, including `spec.profileOverrides.containerEnv` through the overlay profile.
5. The `AIMRuntimeConfig` `spec.env`.
6. The `AIMClusterRuntimeConfig` `spec.env`.

The AIMService and runtime config env go on the service's InferenceService, and KServe merges them over the env of the profile's ServingRuntime by name. They don't change the profile, the profile cache or the ServingRuntime, so a new variable doesn't download the model again. For a service with `servingAPI: LLMInferenceService`, they go on the `LLMInferenceService` in the same order, and KServe merges them over its base template, the profile's projected config and the configs in `spec.llmInferenceService.baseRefs`. AIM Engine escapes `{{` in their values, because KServe renders the merged spec as a Go template.

KServe merges two entries with the same name field by field. Because of this, a `spec.env` entry replaces a profile `containerEnv` entry only when both are literal values (`value`, not `valueFrom`) and the `spec.env` value isn't empty. AIM Engine leaves out, without a warning, a `spec.env` entry for a name that the profile sets when the entry uses `valueFrom`, when the profile entry uses `valueFrom`, or when the entry has an empty value. The profile value stays then. A `spec.env` entry for a name that the profile doesn't set is always used.

`AIM_ENGINE_ARGS` holds JSON engine arguments and is merged key by key: the AIMService `spec.env` value wins over the profile `containerEnv` value, which wins over the runtime config values, for each key. Nested objects are merged the same way. If either value isn't a JSON object, the higher value replaces the lower one. When the profile sets `AIM_ENGINE_ARGS` with `valueFrom`, the profile value is used alone. The AIM runtime then merges `AIM_ENGINE_ARGS` over the profile `engineArgs`, so a top-level key in `AIM_ENGINE_ARGS` wins over the same key in `engineArgs`. A direct NVIDIA vLLM profile doesn't read `AIM_ENGINE_ARGS`: its engine arguments come only from `engineArgs`, including `spec.profileOverrides.engineArgs`.

To change a container variable for one service, `spec.env` is enough. To change an engine variable, use `spec.profileOverrides.engineEnv`. This creates an overlay profile. With a Shared cache the overlay reuses the downloaded weights; with a Dedicated cache it downloads them again.

Changing a runtime config's `spec.env` restarts the inference pods of every service that gets the changed variables, because the env is part of each predictor's pod template.

### Download Job env

The model download, size check, adapter download and adapter subtree sync Jobs get this env, highest first:

1. Env that AIM Engine sets: the CA trust env and, with a typed S3 connection, its S3 env.
2. The `AIMArtifact` `spec.env`. AIM Engine builds it from the model source `env`, then the AIMService `spec.caching.env`, then the AIMProfile `caching.env`. With a typed S3 connection, only the `AIM_S3_*` tuning variables are allowed here. The subtree sync Job has no artifact.
3. The `AIMRuntimeConfig` `spec.caching.env`.
4. The `AIMClusterRuntimeConfig` `spec.caching.env`.
5. Downloader defaults, such as `AIM_DOWNLOADER_PROTOCOL=XET,HF_TRANSFER`, and the download filter.

The runtime config `spec.env` doesn't reach these Jobs. The AIMService `spec.env` doesn't either.

Each Job reads the runtime config that applies to it. The model download and size check Jobs read the runtime config of their `AIMArtifact`, and the subtree sync Job reads the service's runtime config. An adapter download Job reads the `spec.caching.env` of the adapter `AIMArtifact`'s runtime config over the service's.

### Download protocol strategy

`AIM_DOWNLOADER_PROTOCOL` controls the sequence of protocols tried when downloading HuggingFace models. See [Model Caching — Download Protocol Strategy](caching.md#download-protocol-strategy) for the full mechanism.

Cluster default for environments where XET is unreliable:

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  caching:
    env:
      - name: AIM_DOWNLOADER_PROTOCOL
        value: "HTTP,XET"
```

Namespace override preferring plain HTTP:

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMRuntimeConfig
metadata:
  name: default
  namespace: ml-team
spec:
  caching:
    env:
      - name: AIM_DOWNLOADER_PROTOCOL
        value: "HTTP"
```

## Label propagation

Runtime configs can propagate labels from parent AIM resources to their child Kubernetes resources. Useful for cost allocation, ownership tracking, and compliance.

### Configuration

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMRuntimeConfig
metadata:
  name: default
  namespace: ml-team
spec:
  labelPropagation:
    enabled: true
    match:
      - "org.example/cost-center"
      - "org.example/team"
      - "compliance.example/*"
```

### Propagation graph

When enabled, labels matching the `match` patterns are automatically copied:

- **AIMService** → `InferenceService` or `LLMInferenceService`, `HTTPRoute`, PVCs, auto-created `AIMModel`, `AIMProfileCache`
- **AIMProfileCache** → `AIMArtifact` resources
- **AIMArtifact** → PVCs, download `Job`s
- **AIMModel** / **AIMClusterModel** → `AIMProfile` (discovery), child `AIMProfileSet` (derivation)
- **AIMProfileSet** / **AIMClusterProfileSet** → derived `AIMProfile`s / `AIMClusterProfile`s
- **AIMClusterModelSource** → the `AIMClusterModel`s it creates

`AIMProfileSet`, `AIMClusterProfileSet` and `AIMClusterModelSource` have no field that names a runtime config, so they always use the one named `default`. The models that create profile sets, those with `spec.profiles` or `spec.derivedFrom`, can't name one either, so a model and its profile set read the same runtime config. An `AIMClusterModelSource` writes a model that it discovers in a registry only when it creates the model. A later change to the source's labels or to `labelPropagation` therefore reaches only the models declared in its `spec.models`, at the source's next sync.

### Pattern matching

| Pattern | Matches |
|---|---|
| `"org.example/team"` | Exactly this label key |
| `"org.example/*"` | Any label whose key starts with `org.example/` |
| `"compliance.*/severity"` | Labels like `compliance.sec/severity`, `compliance.audit/severity` |

### Job-specific handling

For `Job` resources, propagated labels are applied to **both**:

1. The `Job`'s metadata labels.
2. The `Job`'s `PodTemplateSpec` labels.

This enables pod-level tracking, so discovery and download pods inherit the same cost-allocation labels as the parent service.

### Inference pods

KServe copies the `InferenceService` labels to the predictor pods, so propagated labels reach them. KServe does not copy the `LLMInferenceService` labels to its workload pods, so for `spec.servingAPI: LLMInferenceService` AIM Engine also sets the propagated labels in the `LLMInferenceService` `spec.labels`, which KServe applies to the pods. The keys KServe uses to select the workload pods (`app.kubernetes.io/name`, `app.kubernetes.io/part-of` and `app.kubernetes.io/component`) are left out there, even when a pattern matches them.

### Example: multi-tenant cost tracking

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  labelPropagation:
    enabled: true
    match:
      - "org.example/cost-center"
      - "org.example/department"
      - "org.example/project"
```

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMService
metadata:
  name: qwen-chat
  namespace: ml-team
  labels:
    org.example/cost-center: "eng-ml"
    org.example/department: "engineering"
    org.example/project: "chatbot-v2"
spec:
  model:
    name: qwen-qwen3-32b
```

The operator propagates these labels to the `InferenceService`, `HTTPRoute`, `AIMProfileCache`, `AIMArtifact`s, PVCs, and download Jobs, enabling cost tracking and chargeback at the infrastructure level.

## Error and warning behaviour

### Missing explicit config

A workload that explicitly references a non-existent config:

```yaml
spec:
  runtimeConfigName: non-existent
```

Results in:

- Reconciliation fails.
- `ConfigValid=False / ReferenceNotFound`.
- Status goes to `Failed` or `Degraded`.
- Reconciliation retries until the config appears.

### Missing default config

When the implicit `default` config doesn't exist:

- `RuntimeConfigReady=True / DefaultConfigNotFound`.
- A `Normal` event is emitted on the first reconcile with reason `DefaultConfigNotFound`.
- Reconciliation continues without runtime-config overrides.
- Workloads relying on private registries may fail later unless a namespace config supplies credentials.

This lets workloads without special requirements run on a fresh cluster without a `default` config.

## Operator namespace

The AIM controllers determine the operator namespace from the `AIM_SYSTEM_NAMESPACE` environment variable (default: `aim-system`). Cluster-scoped workflows, such as `AIMClusterModel` discovery and image inspection, run auxiliary pods in this namespace and resolve namespaced runtime configs there.

## Related documentation

- [Models](models.md) — How models use runtime configs for discovery
- [Profiles](profiles.md) — Self-contained runtime configurations (v1alpha2)
- [Services](services.md) — How services consume runtime config
- [Deploying Services](../guides/deploying-services.md) — Practical service configuration
- [Model Caching](caching.md) — Download protocol strategy and cache architecture
- [Storage Configuration](../admin/storage-configuration.md) — Storage classes, PVCs, quotas
