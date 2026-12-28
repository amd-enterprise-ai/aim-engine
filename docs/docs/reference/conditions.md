# Conditions Reference

Every AIM resource reports its state through standard Kubernetes conditions. This page catalogs all conditions, their reasons, and what triggers them.

## Reading conditions

```bash
kubectl get aimservice <name> -o jsonpath='{.status.conditions}' | jq
```

Each condition has:

- **type** — The condition name (e.g., `Ready`)
- **status** — `True`, `False`, or `Unknown`
- **reason** — Machine-readable cause
- **message** — Human-readable description
- **lastTransitionTime** — When the status last changed

## Framework conditions

These conditions are managed by the reconciliation framework and appear on **all** AIM resources.

### DependenciesReachable

Whether upstream dependencies (referenced models, profiles, configs) can be fetched.

| Status | Reason | Description |
|---|---|---|
| `True` | `Reachable` | All dependencies are reachable |
| `False` | `InfrastructureError` | Cannot reach one or more dependencies |

### AuthValid

Whether authentication and authorization for referenced secrets and registries are valid.

| Status | Reason | Description |
|---|---|---|
| `True` | `AuthenticationValid` | Authentication and authorization successful |
| `False` | `AuthError` | Authentication or authorization failure |

### ConfigValid

Whether the resource's spec is valid and all referenced resources exist.

| Status | Reason | Description |
|---|---|---|
| `True` | `ConfigurationValid` | Configuration is valid |
| `False` | `InvalidSpec` | Configuration validation failed |
| `False` | `RoutingRequiredForScaleToZero` | `minReplicas: 0` is set but routing is not enabled. See [ScaleToZeroConfig](#scaletozeroconfig). |
| `False` | `ActivationMetricQueryInvalid` | The scale-from-zero activation metric query cannot be resolved. See [ScaleToZeroConfig](#scaletozeroconfig). |
| `False` | `AutoscalingRequiresMetrics` | Autoscaling is configured but no scaling trigger resolves. See [AutoscalingConfig](#autoscalingconfig). |
| `False` | `ReferenceNotFound` | A referenced resource does not exist |

### Ready

Overall readiness — the aggregate of all other conditions and component health.

| Status | Reason | Description |
|---|---|---|
| `True` | `AllComponentsReady` | All components are ready |
| `False` | `ComponentsNotReady` | One or more components are not ready |
| `False` | `Progressing` | Waiting for components to become ready |

When a component fails, `Ready` takes that component's reason. `AIMService` also reports `Ready=False` with reason `RolloutInProgress` while a new predictor or LLMInferenceService workload revision is not ready and the previous revision still serves, or `RolloutStalled` once that revision can't progress. See [InferenceServiceReady](#inferenceserviceready).

## Template-era fields condition

### TemplateFieldsIgnored

`TemplateFieldsIgnored=True` with reason `TemplateFieldsSet` lists spec fields that only configured templates and have no effect on profile-based serving. A `Warning` event is emitted when the condition appears; the operator logs it at info level, not as an error. It does not participate in the `Ready` rollup and is removed once the fields are removed.

`spec.model` can't be edited in place, so for `spec.model.custom` the message names the merge patch that removes it and selects an `AIMProfile` in one step, `{"spec":{"model":null,"profile":{"name":"<AIMProfile>"}}}`. See [Replace unservable services](../admin/upgrading.md#replace-unservable-services).

| Resource | Reported fields |
|---|---|
| `AIMService` | `spec.template`, `spec.overrides`, `spec.model.custom` |
| `AIMModel` / `AIMClusterModel` | `spec.discovery.createServiceTemplates` (when `false`), `spec.defaultServiceTemplate`, `spec.custom`, `spec.customTemplates`, `spec.env`, `spec.resources` |

See [Template-era fields](../concepts/models.md#template-era-fields) for the model equivalents.

## AIMService conditions (v1alpha2)

`AIMService` reports per-component conditions in addition to the framework conditions. The condition catalog covers profile resolution, cache, KServe runtime, routing, and autoscaling.

### ProfileReady

| Status | Reason | Description |
|---|---|---|
| `True` | `ProfileResolved` | Profile found and is deployable |
| `False` | `ProfileNotFound` | No matching `AIMProfile` / `AIMClusterProfile`. For the image shape (`spec.model.image`), this also covers the transient "auto-creating AIMModel; waiting for discovery" window — the message text disambiguates. |
| `False` | `ModelHasNoProfiles` | The `AIMModel` or `AIMClusterModel` the service resolves through reports [`ProfilesAvailable=False`](#profilesavailable); the message names the model and the cause |
| `False` | `ProfileNotReady` | Profile exists but its own `Ready` condition is false |
| `False` | `NoNodesForAllocation` | The profile has matching nodes, but none for the service's accelerator allocation mode. With `spec.resources`, the nodes that fit the service's resources count. The message gives the node counts per mode. It names the mode that has nodes when the service can use that mode, or, while the service's pods still hold GPUs through its current mode, says that the service moves once they have stopped. Without such pods, it gives the time the service moves, two minutes after its mode had no node left |
| `False` | `BaseProfile` | `spec.profile.name` resolved to a base profile (not deployable) |
| `False` | `ProfileSelectorAmbiguous` | Selector returned multiple equally-scored candidates |

When `ProfileReady=False`, the controller suppresses downstream component conditions (`InferenceServiceReady`, `HTTPRouteReady`) — the resources aren't being created until profile resolution succeeds.

`ProfileNotFound` and `ModelHasNoProfiles` only clear after a spec change or a new `AIMProfile`, so they emit a `Warning` event when they appear and are logged at info level, not as errors.

### RuntimeConfigReady

| Status | Reason | Description |
|---|---|---|
| `True` | `RuntimeConfigResolved` | Runtime config found (or no runtime config required) |
| `False` | `ReferenceNotFound` | Referenced runtime config does not exist |

### ProfileCacheReady

Tracks the `AIMProfileCache` lifecycle.

| Status | Reason | Description |
|---|---|---|
| `True` | `ProfileCacheReady` | The profile cache is Ready |
| `False` | `ProfileCacheNotFound` | The profile cache is not created yet |
| `False` | `ProfileCacheNotReady` | The profile cache exists but is not Ready, or a Shared profile cache has not processed its latest spec yet. The message includes the cache's own Ready message, such as a failed download, and names the `aim.eai.amd.com/reconciliation-paused` annotation when it is set |
| `False` | `FetchError` | The operator could not read the profile cache |

### ProfileRuntimeReady

Tracks the namespaced profile `ServingRuntime` and its same-name ConfigMap before AIM Engine creates or updates the InferenceService.

| Status | Reason | Description |
|---|---|---|
| `True` | `ProfileRuntimeReady` | Both projection siblings match the current profile and cache content hash |
| `False` | `ProfileRuntimeMaterializing` | One or both projection siblings do not exist yet |
| `False` | `ProfileRuntimeConverging` | Both siblings exist, but one or both have not converged to the expected content hash, or the matching Shared profile cache has not processed its latest spec yet |
| `False` | `FetchError` | AIM Engine could not read one of the projection siblings |

`ProfileRuntimeConverging` can be transient because the two resources are updated independently. If the message names a Shared `AIMProfileCache`, check that cache's conditions and the `reconciliation-paused` annotation instead. Otherwise, if it persists, check for unsupported out-of-band changes to generated `aim-*` resources. See [Consistency and rollout guarantees](../guides/bring-your-own-kserve.md#consistency-and-rollout-guarantees).

### InferenceServiceReady

| Status | Reason | Description |
|---|---|---|
| `True` | `RuntimeReady` | KServe `InferenceService` is serving |
| `True` | `RuntimeScaling` | Predictor pods on the current revision are ready while KServe reports the InferenceService not ready, for example during a scale-up |
| `False` | `CreatingRuntime` | Creating or updating the InferenceService |
| `False` | `PodCreationFailed` | The predictor Deployment cannot create a pod because the API server or an admission policy refuses it, for example because of a LimitRange or a ResourceQuota. The message contains the refusal text. The service status is `Failed` until a pod can be created. While an older predictor pod is ready, the reason stays `RuntimeScaling`, or `RolloutInProgress` during a rollout, and its message contains the refusal text. While a new predictor pod starts, the reason is `CreatingRuntime` and its message contains the refusal text |
| `False` | `RolloutInProgress` | A new predictor revision is not ready yet while previous-revision pods keep serving. `status.status` stays `Running` and `Ready` is `False` with this reason. The message names a Pending pod and, when the scheduler reports one, its reason, such as `Unschedulable`, and the refusal text when the predictor Deployment cannot create a pod |
| `False` | `RolloutStalled` | The new predictor revision can't progress while previous-revision pods keep serving: one of its pods is in `CrashLoopBackOff`, or the predictor Deployment reports `ProgressDeadlineExceeded`. `status.status` stays `Running` and the service emits a Warning event. The message names the Deployment and the blocking pod with its reason, and the refusal text when the predictor Deployment cannot create a pod. It returns to `RolloutInProgress` or `True` on its own once the rollout resumes or finishes |

### InferenceServicePodsReady

Tracks whether the predictor pods are running and ready.

| Status | Reason | Description |
|---|---|---|
| `False` | `PodCreationFailed` | No predictor pod is ready, and the ResourceClaim of a Pending DRA pod can't be created from its ResourceClaimTemplate, for example because a quota refuses it. The message names the pod and gives the `FailedResourceClaimCreation` event text. The service status is `Failed` until the claim is created |

### LLMInferenceServiceReady

Replaces `InferenceServiceReady` when `status.servingAPI` is `LLMInferenceService`. `LLMInferenceServicePodsReady` replaces `InferenceServicePodsReady` the same way.

| Status | Reason | Description |
|---|---|---|
| `True` | `RuntimeReady` | KServe `LLMInferenceService` is ready and the workload Deployment has no rollout in progress |
| `True` | `RuntimeScaling` | Workload pods on the current revision are ready while KServe reports the LLMInferenceService not ready, for example during a scale-up |
| `False` | `CreatingRuntime` | Creating the LLMInferenceService. While a workload pod starts and the workload Deployment cannot create another one, the message contains the refusal text |
| `False` | `PodCreationFailed` | The workload Deployment cannot create a pod because the API server or an admission policy refuses it, for example because of Pod Security admission or a ResourceQuota. The message contains the refusal text. The service status is `Failed` until a pod can be created. While an older workload pod is ready, the reason stays `RuntimeScaling`, or `RolloutInProgress` during a rollout, and its message contains the refusal text |
| `False` | `RolloutInProgress` | A new workload revision is not ready yet while previous-revision pods keep serving. KServe keeps the LLMInferenceService `Ready` during a rollout, so AIM Engine reads the workload Deployment. Otherwise as for [InferenceServiceReady](#inferenceserviceready) |
| `False` | `RolloutStalled` | The new workload revision can't progress while previous-revision pods keep serving: one of its pods is in `CrashLoopBackOff`, or the workload Deployment reports `ProgressDeadlineExceeded`. Otherwise as for [InferenceServiceReady](#inferenceserviceready) |
| `False` | `LLMInferenceServiceNotReady` | KServe reports the LLMInferenceService not ready; the message carries KServe's reason |

### LLMInferenceServiceBaseRefsReady

Set only when `spec.llmInferenceService.baseRefs` is non-empty.

| Status | Reason | Description |
|---|---|---|
| `True` | `LLMInferenceServiceConfigsResolved` | Every referenced config exists and sets no field AIM Engine owns |
| `False` | `LLMInferenceServiceConfigNotFound` | A referenced config exists in neither the service namespace nor KServe's system namespace |
| `False` | `LLMInferenceServiceConfigConflict` | A referenced config sets `spec.router`, `spec.replicas`, `spec.scaling`, `spec.prefill`, `spec.worker`, `spec.model.lora`, or `spec.tracing` |
| `False` | `FetchError` | A referenced config could not be read; the message names it and carries the API error |

### ServingAPIReady

Set only when `spec.servingAPI` is `LLMInferenceService`.

| Status | Reason | Description |
|---|---|---|
| `True` | `ServingAPISupported` | AIM Engine can serve the service through a KServe LLMInferenceService |
| `False` | `ServingAPIUnsupported` | AIM Engine runs without the LLMInferenceService CRDs or with `--enable-llm-inference-service=false`. Drives `ConfigValid=False` |
| `False` | `LLMInferenceServiceTLSEnabled` | KServe's `enableLLMInferenceServiceTLS` is on in the `ingress` entry of `inferenceservice-config`. KServe then probes and serves the workload over HTTPS, which AIM images do not support. Drives `ConfigValid=False`; AIM Engine rechecks the setting every minute |
| `False` | `FetchError` | KServe's `inferenceservice-config` could not be read or its `ingress` entry could not be parsed |

### LLMInferenceServiceAutoscalingReady

Set only when an autoscaled service is served by an LLMInferenceService. The per-service metric collector sidecar needs the `opentelemetry.io/v1beta1` OpenTelemetryCollector CRD.

| Status | Reason | Description |
|---|---|---|
| `True` | `OpenTelemetryCollectorAvailable` | The cluster serves the OpenTelemetryCollector CRD |
| `False` | `OpenTelemetryCollectorUnavailable` | Drives `ConfigValid=False`. Install the OpenTelemetry Operator and restart AIM Engine, or use a fixed replica count |

### ProfileContractIntact

Set only when `spec.llmInferenceService.baseRefs` is non-empty and every referenced config resolved. Reports whether the configs override the profile's contract: its engine image and launch, its accelerator count, or its node affinity. Overrides are allowed and are the config author's responsibility, so this condition is **informational only** and excluded from the `Ready` rollup. See [Additional LLMInferenceServiceConfigs](../concepts/services.md#additional-llminferenceserviceconfigs).

| Status | Reason | Description |
|---|---|---|
| `True` | `NoProfileOverrides` | The configs leave the profile's contract alone |
| `False` | `ProfileContractOverridden` | The message lists each config and the fields it overrides, including `spec.parallelism` and `spec.kvCacheOffloading`, which have no effect with the profile's launch. Emits a warning event on transition |

### HTTPRouteReady

Set only when `spec.routing.enabled: true`.

| Status | Reason | Description |
|---|---|---|
| `True` | `HTTPRouteAccepted` | `HTTPRoute` accepted by the Gateway |
| `False` | `HTTPRoutePending` | `HTTPRoute` exists but is still pending acceptance |
| `False` | `PathTemplateInvalid` | `spec.routing.pathTemplate` failed to resolve |
| `False` | `GatewayNotConfigured` | Routing enabled but no `gatewayRef` configured |

### HPAReady

Set only while `spec.minReplicas`, `spec.maxReplicas` or `spec.autoScaling` is configured. AIM Engine removes it when you remove all three.

| Status | Reason | Description |
|---|---|---|
| `True` | `HPAOperational` | HPA is active and metrics are available |
| `False` | `HPANotFound` | Waiting for KEDA to create HPA |
| `False` | `WaitingForMetrics` | InferenceService not ready yet; metrics unavailable |

### ActivationMetricAvailable

Reports whether the HPA has read KEDA's zero-to-one activation trigger. AIM Engine first verifies that scale-to-zero routing and the selected gateway provider's activation query are valid. It then checks that the HPA spec contains the expected number of external metrics—one activation trigger plus every resolved user scaling trigger—before resolving the exact `s0-*` metric and requiring the same name with a current value in `HPA.status.currentMetrics`. This prevents a stale user-only HPA from being mistaken for activation evidence during configuration changes. A reported value of zero is valid evidence that the query is readable.

The aggregate HPA `ScalingActive` condition is diagnostic context only because any `s1-*` or later user metric can make it `True`. When `s0-*` is unavailable, the condition message lists any other external metrics that the HPA did report, but those metrics do not affect the activation verdict.

This condition is **informational only** — unlike the `*Ready` conditions it is deliberately excluded from the `Ready` rollup, so it never changes the service's status or its scaling behaviour. AIM Engine reports the signal; acting on it is the cluster administrator's call.

Set only when **all** of the following hold: `spec.minReplicas: 0`, routing is enabled, the provider-neutral activation query resolves, the KEDA-managed HPA is observable, and the predictor is currently running at least one replica. Invalid routing or activation-query configuration is reported by `ScaleToZeroConfig` instead, avoiding duplicate or misleading conditions. The running-replica constraint makes runtime availability unambiguous — KEDA normally retains replicas when a trigger cannot be evaluated. At zero replicas an absent series can be the gateway counter's normal lazy resting state, so the condition is removed rather than reported.

| Status | Reason | Description |
|---|---|---|
| `True` | `MetricAvailable` | The HPA reported the exact `s0-*` zero-to-one metric in `currentMetrics`; the activation query is readable |
| `Unknown` | `AwaitingActivationMetric` | Waiting for the HPA to report that exact metric, within the grace period covering HPA creation and transient collector restarts |
| `False` | `ActivationMetricUnavailable` | The HPA has not reported that exact metric for longer than the grace period; the service may not wake after scaling to zero. Emits a warning event. |

When `ActivationMetricUnavailable` is reported, compare the HPA's `s0-*` spec metric with its `currentMetrics` entries, then verify the selected gateway provider's activation counter and scale-from-zero collector path. For Envoy Gateway, also verify that the Lua `EnvoyExtensionPolicy` is accepted and that the gateway has served at least one request for this service's `HTTPRoute` (the counter is created lazily on first request). See [Optional Envoy Gateway scale-from-zero](../admin/envoy-gateway-scale-from-zero.md) for policy installation and verification.

### ScaleToZeroConfig

Validates that routing is enabled when `spec.minReplicas: 0` is set. The scale-from-zero trigger depends on a gateway metric associated with an `HTTPRoute`; without routing, the service could not wake from zero replicas.

| Status | Reason | Description |
|---|---|---|
| `False` | `RoutingRequiredForScaleToZero` | `minReplicas: 0` with routing disabled. Drives `ConfigValid=False` (`InvalidSpec` category) and emits an `InvalidSpec` event. Fix by enabling routing (`spec.routing.enabled: true` or `runtimeConfig.routing.enabled`) or setting `minReplicas >= 1`. |
| `False` | `ActivationMetricQueryInvalid` | Gateway activation is disabled with `gatewayProvider=none`, the selected custom provider has no `scaleFromZero.activationMetricQueryTemplate`, the template contains an unsupported placeholder, or its resource names cannot be derived. Drives `ConfigValid=False` and prevents creation of a scale-to-zero configuration that cannot wake. |

When valid, this check is silent — no condition or component-health entry is emitted.

### AutoscalingConfig

Validates that whenever autoscaling is configured (`spec.minReplicas`/`spec.maxReplicas`/`spec.autoScaling`) at least one KEDA scaling trigger resolves. The controller stamps `autoscalerClass=external` on the InferenceService and owns the KEDA `ScaledObject` directly, but that `ScaledObject` is only created when a trigger exists — the scale-from-zero activation trigger (`minReplicas: 0`) or a user-defined `spec.autoScaling.metrics` entry. Configuring autoscaling with neither leaves the predictor under external scaling control with nothing to drive it, so the declared replica bounds are never enforced (e.g. `maxReplicas` is set but the deployment never scales). AIM Engine rejects the spec instead of creating it.

| Status | Reason | Description |
|---|---|---|
| `False` | `AutoscalingRequiresMetrics` | Autoscaling configured but no trigger resolves. Drives `ConfigValid=False` (`InvalidSpec` category) and emits an `InvalidSpec` event. Fix by adding a metric (`spec.autoScaling.metrics`), setting `minReplicas: 0` for scale-from-zero, or using `spec.replicas` for a fixed replica count. |

When valid, this check is silent — no condition or component-health entry is emitted.

### OpenTelemetryCollectorReady

Reports a problem with the `OpenTelemetryCollector` that AIM Engine creates to feed the pod metrics of `spec.autoScaling.metrics` to KEDA. The OpenTelemetry Operator injects the collector as a sidecar into the serving pods. AIM Engine creates the collector of LLMInferenceService-served services, and of InferenceService-served services whose [`podMetricsCollector.provider`](../concepts/runtime-config.md#pod-metrics-collector) is `AIMEngine`; otherwise KServe creates it and this condition is not set. AIM Engine checks at startup whether the cluster serves the `opentelemetry.io/v1beta1` `OpenTelemetryCollector` API.

| Status | Reason | Description |
|---|---|---|
| `False` | `OpenTelemetryCollectorUnavailable` | The service declares `spec.autoScaling.metrics`, but the cluster did not serve the `OpenTelemetryCollector` API when AIM Engine started. Drives `ConfigValid=False` (`InvalidSpec` category), so AIM Engine neither creates nor updates the InferenceService of the service. Fix by installing the OpenTelemetry Operator and restarting AIM Engine. LLMInferenceService-served services report this on `LLMInferenceServiceAutoscalingReady` instead. |
| `False` | `OpenTelemetryCollectorPending` | AIM Engine waits for the collector before it creates the serving workload, so the first pods get the sidecar. Normally lasts one reconcile. |
| `False` | `ApplyFailed` | The API server refused the collector, for example because of a ResourceQuota or an admission policy; the message has the error. AIM Engine retries every 30 seconds and does not create a new serving workload until the collector exists. |
| `False` | `OpenTelemetryCollectorHandoverStuck` | The collector `<isvc-name>-predictor` that AIM Engine needs to create, for example after deleting the one KServe created, has been terminating for more than two minutes, because the OpenTelemetry Operator has not removed its finalizer. Running pods keep their sidecar. New predictor pods get the sidecar of the terminating collector; in a namespace that enforces `restricted`, Pod Security admission refuses them if KServe created that collector. The service is `Degraded`. Check that the OpenTelemetry Operator is running. After AIM Engine has created its collector, restart the predictor pods that were created in the meantime. |

When the collector is in order, the condition is removed.

### PodMetricsForwarded

Informational; it never affects `Ready`. Set only while a metric in `spec.autoScaling.metrics` sets `query` without `metricNames`. The collector sidecar, whether KServe or AIM Engine creates it, forwards only the metrics in `metricNames`, so the trigger of such a metric receives no data.

| Status | Reason | Description |
|---|---|---|
| `False` | `QueryMetricsNotListed` | The message names the metrics, for example `spec.autoScaling.metrics[1]`. List the metrics that each query reads in `metricNames`. |

### HostMemoryFloorMet

Informational; it never affects `Ready`. Set only while `spec.resources` sets memory and the effective memory limit, after merging over the resolved profile's `status.resources`, is below the profile's `spec.minHostMemory` plus its `/dev/shm` size. The override still applies, so the model may be OOMKilled. A Warning event is emitted when the condition appears. See [Host memory floor](../concepts/profiles.md#host-memory-floor).

| Status | Reason | Description |
|---|---|---|
| `False` | `MemoryLimitBelowFloor` | The message names the effective limit and the amount the profile needs. Raise `spec.resources.limits.memory` or remove it to use the profile's limit. |

### AdapterLoadObserved

Informational; it never affects `Ready`. Set only while an adapter in `status.adapters` is staged and AIM Engine observes the serving pods, whether the service is served as an InferenceService or an LLMInferenceService. It reports whether the last `/v1/models` observation, from which `Loaded` and `loadedReplicas` are derived, reached every ready serving replica. See [Load state](../guides/lora-adapters.md#load-state).

| Status | Reason | Description |
|---|---|---|
| `True` | `ObservationComplete` | Every ready serving replica returned its served models |
| `False` | `ReplicasUnreachable` | At least one ready serving replica did not return its served models; the message gives the number of failed replicas and the first error. Staged adapters keep their last reported state for five minutes from the condition's `lastTransitionTime`, then are reported `Downloaded` without `loadedReplicas`. Emits a warning event on transition |
| `False` | `NoReadyReplicas` | No serving replica is ready, for example after scaling to zero, so staged adapters are reported `Downloaded` without `loadedReplicas` |

## AIMModel / AIMClusterModel conditions (v1alpha2)

### DiscoveryReady

Set for image-backed models (`spec.image` set), including models with inline `spec.profiles`. Tracks the in-cluster discovery Job.

| Status | Reason | Description |
|---|---|---|
| `True` | `DiscoveryCacheValid` | Discovery cache is populated and the spec hash matches |
| `True` | `DiscoverySucceeded` | Discovery Job completed and produced a valid cache |
| `False` | `DiscoveryStarted` | Discovery Job has been launched |
| `False` | `DiscoveryInProgress` | Discovery Job is running |
| `False` | `LogParseFailed` | Discovery completed but logs could not be parsed |
| `False` | `CacheParseFailed` | The discovered profiles or the discovery cache `ConfigMap` could not be parsed. After a discovery Job, the attempt counts as failed and backs off |
| `False` | `DiscoveryFailed` | Discovery Job failed (image pull failure, registry auth, etc.) |
| `False` | `DiscoveryImagePullFailed` | The discovery pod can't pull the image; the Job is deleted and the attempt backs off. An auth or not-found error deletes it right away; for other pull errors the kubelet retries for 10 minutes first |
| `False` | `DiscoveryCountFailed` | Could not count current attempts |
| `False` | `DiscoveryCapReached` | Concurrent discovery cap reached; waiting for slot |
| `False` | `AwaitingDiscovery` | Waiting out the backoff after a failed discovery attempt |
| `False` | `AwaitingImageMetadata` | A missing image or pull secret, or an invalid reference, holds off discovery; rechecked every minute |

`status.discovery.lastFailureReason` records the most recent failure reason. During backoff the message names the retry time and that failure. A discovery Job that hasn't finished after an hour fails, so a pod that never starts frees its slot.

### ImageMetadataReady

Set for image-backed models. Tracks the operator's registry read of the labels on `spec.image`. The labels are optional, because discovery runs the image in a Job, so only a missing image or pull secret, or an invalid reference, blocks the model. For any other failure the message starts with "Image labels were not read", and the discovery Job is still created: nodes may reach a registry that the operator cannot. Set `spec.imageMetadata` to supply the labels without a registry read.

| Status | Reason | Description |
|---|---|---|
| `True` | `ImageMetadataFound` | The image labels describe the model |
| `True` | `ImageFound` | The image was read but has no AIM model labels |
| `False` | `ImageNotFound` | The registry has no such repository or tag (HTTP 404). The message names the image. Sets `ConfigValid=False` and blocks the discovery Job |
| `False` | `InvalidImageReference` | `spec.image` is not a valid image reference. Sets `ConfigValid=False` |
| `False` | `SecretNotFound` | A referenced `spec.imagePullSecrets` entry does not exist. Sets `ConfigValid=False` |
| `False` | `ImagePullAuthFailure` | The registry refused access (HTTP 401 or 403). Sets `AuthValid=False`; discovery still runs. Some registries, such as Docker Hub, also answer 401 for a repository that does not exist |
| `False` | `DNSFailure`, `ConnectionRefused`, `NetworkTimeout`, `ConnectionReset`, `NetworkError` | The operator cannot reach the registry. Discovery still runs |
| `False` | `ImageInspectionFailed` | Any other registry failure, such as a 5xx response. Discovery still runs |

The operator reads the image again one minute after an HTTP 401, 403 or 404; until then, only models in the same namespace with the same pull secrets get that answer. After any other registry failure it waits 15 minutes, and every model on the image gets the same failure meanwhile.

For a model with `spec.modelSources`, which runs no discovery, auth and network failures block the model and set `AuthValid=False` or `DependenciesReachable=False`.

### RuntimeImageLineage

Set for image-backed models whose image metadata has no `AIM_BASE_IMAGE_REF`. Only weight-replacing profile copies need that reference, so the condition does not participate in the `Ready` rollup. It is removed once the model has a base image reference.

| Status | Reason | Description |
|---|---|---|
| `False` | `BaseImageRefMissing` | The image does not declare `AIM_BASE_IMAGE_REF`, or is not inspected because `spec.discovery.extractMetadata` is `false`; set `spec.imageMetadata` with `baseImageRef` to allow weight-replacing copies |
| `False` | `BaseImageRefInspectionFailed` | Re-inspecting metadata cached by an earlier release failed; the message includes the registry error, and the cached metadata stays in use |

### ProfilesAvailable

Set to `False` when the model's spec produces no `AIMProfiles`. The model stays `Ready`, because the condition does not participate in the `Ready` rollup; an `AIMService` that resolves through the model fails with `ModelHasNoProfiles` instead. A `Warning` event is emitted when the condition appears. The condition is removed once the spec produces `AIMProfiles` or managed `AIMProfiles` exist.

| Status | Reason | Description |
|---|---|---|
| `False` | `NoDeployableProfiles` | The message names the cause and the fix: `spec.discovery.extractMetadata` is `false` (set it to `true`); `spec.modelSources` is set on an image model; or none of `spec.image`, `spec.modelId` and `spec.profiles` is set. For the last two, see [Replace models without a native path](../admin/upgrading.md#replace-models-without-a-native-path). |

### DerivationReady

Set when `spec.profiles` is configured, including image-backed inline overrides. Mirrors the child `AIMProfileSet`'s `DerivationReady`.

| Status | Reason | Description |
|---|---|---|
| `True` | `ManagedProfilesReady` | All derived profiles are ready |
| `False` | `Progressing` | Derivation in progress |
| `False` | `NoMatchingProfiles` | Selector matched zero source candidates |
| `False` | `NoEligibleProfiles` | Profiles matched the selector and version policy, but none were published as copyable |
| `False` | `Degraded` | One or more derived profiles failed |

### Ready (managed profile rollup)

| Status | Reason | Description |
|---|---|---|
| `True` | `ManagedProfilesReady` | All managed profiles are ready |
| `True` | `ManagedProfilesPartiallyReady` | Some profiles ready, others `NotAvailable` (typically missing hardware) |
| `False` | `ManagedProfilesNotAvailable` | No managed profile is ready and at least one is `NotAvailable` |
| `False` | `NoSupportedProfiles` | Discovery completed but no supported profiles found |
| `False` | `NoCompatibleRuntime` | A model-ID declaration has no configured fallback matching available hardware; the message identifies rejected fallbacks and node-level causes such as missing labels or insufficient allocatable resources |
| `False` | `HardwareNotAvailable` | Generated profiles exist, but their matching hardware is no longer available |
| `False` | `BuildFailed` | Building the desired profile set failed |
| `False` | `NodeInventoryAvailable` | Node-inventory snapshot built (intermediate state) |

With inline `spec.profiles`, readiness follows the selected transformed outputs. `discoveredProfiles` continues to report raw catalog hardware support; source hardware availability is independent of derivation eligibility. A valid current catalog is available to selectors even when the source model's overall `Ready` condition is false.

## AIMProfileSet / AIMClusterProfileSet conditions

### DerivationReady

| Status | Reason | Description |
|---|---|---|
| `True` | `ManagedProfilesReady` | All managed derived profiles are ready |
| `False` | `Progressing` | Derivation in progress |
| `False` | `NoMatchingProfiles` | Selector matched zero source candidates |
| `False` | `NoEligibleProfiles` | Profiles matched the selector and version policy, but none were published as copyable |
| `False` | `Degraded` | One or more derived profiles failed |

`status.managedProfiles.{total,ready,deployable,base,notAvailable}` are always populated (zero values serialised explicitly).

`NoMatchingProfiles` describes a completed source evaluation with no selector/version matches. `NoEligibleProfiles` means matches exist but copyability policy excluded all of them. Pending discovery and source-read or parsing failures are reported separately. Outputs for an unresolved source remain in place while healthy sources continue to reconcile.

## AIMProfile / AIMClusterProfile conditions

### HardwareAvailable

Reports whether the cluster has nodes matching the profile's accelerator labels and resource requests.

| Status | Reason | Description |
|---|---|---|
| `True` | `HardwareAvailable` | Matching nodes found in cluster |
| `True` | `NoAcceleratorSpecified` | No accelerator requirements — profile is always available |
| `False` | `HardwareNotAvailable` | No cluster nodes match accelerator labels and resource requests |

The profile controller watches node events and re-evaluates hardware availability whenever node labels change.

### RuntimeProjected

Reports whether the profile is currently projecting a native KServe runtime (`ServingRuntime` / `ClusterServingRuntime`). This is informational — it does **not** gate the profile's aggregate `Ready`. See [Bring Your Own KServe](../guides/bring-your-own-kserve.md) for the consumer-facing workflow.

| Status | Reason | Description |
|---|---|---|
| `True` | `RuntimeProjected` | A runtime is projected for this profile |
| `False` | `RuntimeDegraded` | The projection gate is no longer satisfied (e.g. matching nodes drained, or the profile is no longer deployable), but a previously-projected runtime is **kept, not deleted** |
| `False` | `RuntimeProjectionFailed` | AIM Engine could not construct a valid projected runtime from the profile |

The condition is silent (absent) when the profile has never projected a runtime. Transient node-list or shared-cache lookup failures preserve its prior value; those outages are reported through framework dependency health instead of being mislabeled as runtime build failures.

:::{admonition} Degraded without garbage collection
:class: note

Projection is additive with **asymmetric teardown**: a runtime is created only while the profile is projectable, but is never deleted merely because the gate later flips — only when the profile itself is deleted (owner-reference GC). So a runtime object can persist while its profile reports `RuntimeProjected=False / RuntimeDegraded`. This deliberately avoids yanking a runtime out from under a native `InferenceService` that references it. The `aim.eai.amd.com/runtime-projection-state` label on the runtime object marks provenance (`projected`) and does not currently flip to `degraded`, so this condition on the profile is the authoritative degraded signal; the runtime's ownerRef / `aim.eai.amd.com/projected.profile` annotation is the way back to it.
:::

### RuntimeProjectionReady

Appears only while runtime construction or its shared-cache lookup is failing, and gates aggregate `Ready`. It is removed after recovery.

| Status | Reason | Description |
|---|---|---|
| `False` | `RuntimeProjectionFailed` | The profile could not be converted into a valid projected runtime |
| `False` | `ProfileCacheLookupFailed` | Shared-cache readiness is temporarily unknown; AIM Engine leaves the last-known runtime untouched and retries |

### RuntimeProjectionElectionReady

Appears only when AIM Engine cannot list the profiles needed to elect a model-slug runtime winner, and gates aggregate `Ready`. The reason reflects the categorized dependency error. It is removed after election succeeds.

### LLMInferenceServiceConfigProjected

Set when AIM Engine runs with [LLMInferenceService support](../admin/kserve-configuration.md#llminferenceservice-support) and the profile projects at least one runtime. Reports the `LLMInferenceServiceConfig` projected next to each runtime of the same name. Informational: it does not gate aggregate `Ready`, and a failure leaves the ServingRuntime projection untouched.

| Status | Reason | Description |
|---|---|---|
| `True` | `LLMInferenceServiceConfigProjected` | The configs are projected |
| `False` | `LLMInferenceServiceConfigProjectionFailed` | The config cannot be rendered, for example because the profile's first model source has no URI scheme |
| `False` | `ApplyFailed` | KServe rejected the apply, typically because the LLMInferenceService controller's webhook is unavailable. Retried every 30 seconds; emits a warning event |

## AIMProfileCache conditions

### ProfileReady

Reports the referenced `AIMProfile` or `AIMClusterProfile`. A profile that no node fits does not gate aggregate `Ready`, so a service whose `spec.resources` fit a node can still deploy it and mount the cache. Every other not-ready profile keeps the cache from becoming `Ready`.

| Status | Reason | Description |
|---|---|---|
| `True` | the profile's reason | The profile is `Ready` |
| `False` | `HardwareNotAvailable` | No node matches the profile's accelerator labels and resources. The cache is `Ready` once its artifacts are; a `Warning` event is emitted when this appears |
| `False` | `ReferenceNotFound` | The profile does not exist; the cache is `Failed` |
| `False` | the profile's reason | The profile is not ready for another reason; the cache is not `Ready` |

### ArtifactsReady

| Status | Reason | Description |
|---|---|---|
| `True` | `AllCachesReady` | All artifacts downloaded |
| `False` | `Creating` | Creating artifact resources |
| `False` | `CachesNotReady` | Some artifacts not ready |

### ArtifactsReplacing

Appears when an artifact the cache serves no longer matches its model source, typically after the source's `downloadFilter` changed. It does not gate aggregate `Ready`: the served artifact stays in `status.artifacts` until its replacement is `Ready`. See [Replacing an artifact](../concepts/caching.md#replacing-an-artifact).

| Status | Reason | Description |
|---|---|---|
| `True` | `ReplacingArtifacts` | The replacement artifact is being created or downloaded; the message names both artifacts |
| `True` | `ReplacementFailed` | The replacement failed or its download stalled (`Degraded`); the cache keeps serving the old artifact and the message carries the error |
| `False` | `ArtifactsReplaced` | The cache switched to a `Ready` replacement; an event names the old and new artifacts |

## AIMArtifact conditions

### Ready

| Status | Reason | Description |
|---|---|---|
| `True` | `Verified` | Download complete and verified |
| `False` | `Downloading` | Download in progress |
| `False` | `Verifying` | Verifying downloaded data |
| `False` | `RetryBackoff` | Waiting before retrying a failed download |
| `False` | `Failed` | Terminal failure |

## Condition polarity

Readiness and health conditions follow positive polarity — `status: True` means healthy. `TemplateFieldsIgnored` is the explicit non-health exception: `True` means template-only fields are set, and it never gates readiness. When building dashboards or alerting:

- **Green** — condition `status: True`
- **Yellow** — condition `status: False` with reason containing `Progressing`, `Creating`, `Awaiting`, `Started`
- **Red** — condition `status: False` with reason containing `Failed`, `Error`, `NotFound`, `Invalid`, `NotAvailable`
