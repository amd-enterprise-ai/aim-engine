# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

<!-- Populate this section during release-prep, then rename to the release version -->

### Fixed
- **A Pending predictor pod shows its current scheduling problem.** `InferenceServicePodsReady` showed the oldest `FailedScheduling` event of the pod, not the latest, because the scheduler's events have no `lastTimestamp`. After a node was uncordoned, for example, the service kept saying that the node was unschedulable.

## [0.2.8] - 2026-12-03

### Breaking
- **Template kinds removed.** `AIMServiceTemplate`, `AIMClusterServiceTemplate` and `AIMTemplateCache`, their CRDs, and the template serving pipeline are removed. Delete the template objects before you upgrade; see [Delete template objects](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#delete-template-objects). (#68)
- **`aim-template-migration` removed.** Move any remaining template services on v0.2.7, with or without the tool; see [Move template services](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#move-template-services). (#68)
- **Models serve only through profiles.** AIMModels and AIMClusterModels, including those discovered by an AIMClusterModelSource, no longer create service templates. See [Replace models without a native path](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#replace-models-without-a-native-path). (#68)
- **v1alpha1 AIMService, AIMModel and AIMClusterModel are no longer served.** Existing objects stay readable and updatable at v1alpha2, but v1alpha1 manifests for these kinds fail to apply; see [Update v1alpha1 manifests](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#update-v1alpha1-manifests).
- **Download Jobs read only `spec.caching.env`.** The download, size-check and adapter Jobs no longer read `spec.env` of runtime configs. Move download settings such as `HF_TOKEN`, `HF_ENDPOINT`, `AIM_DOWNLOADER_PROTOCOL`, `AWS_*` and proxy variables to `spec.caching.env` (Helm: `clusterRuntimeConfig.spec.caching.env`) before or with the operator upgrade, and keep in `spec.env` whatever inference containers also need. The preflight fails until each variable is moved. Default Helm installs are unaffected. See [Move download settings to `spec.caching.env`](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#4-move-download-settings-to-speccachingenv).

### Added
- **AIMServices can be served through a KServe `LLMInferenceService`.** Set the immutable `spec.servingAPI` to `LLMInferenceService`; the default stays `InferenceService`, and `status.servingAPI` reports the choice. Each profile that projects a ServingRuntime also projects an `LLMInferenceServiceConfig`. Routing and autoscaling stay AIM-owned, and `spec.llmInferenceService.baseRefs` merges extra configs after the profile's. See [Serving API](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/concepts/services.md#serving-api). (#67)
- **AIM images can declare a download filter.** A `download_filter` in an image's profile YAML is copied onto the profile's model source as `downloadFilter`, and the profile cache downloads only those files. A declared filter wins over the runtime config's `storage.downloadFilter`. The filter is part of the artifact's identity, so a source that gains one is downloaded again while the current artifact keeps serving until the new one is Ready. See [Download filters declared by AIM images](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#download-filters-declared-by-aim-images). (#49)
- **`spec.caching.env` in runtime configs.** `AIMRuntimeConfig` and `AIMClusterRuntimeConfig` get `spec.caching.env` for download Jobs. The namespace runtime config wins over the cluster one by name, and `AIMArtifact.spec.env` wins over both. (#87, #88)
- **v1alpha2 for AIMArtifact, AIMRuntimeConfig, AIMClusterRuntimeConfig and AIMClusterModelSource.** These kinds are served at v1alpha2 as well as v1alpha1. v1alpha1 remains the storage version, so objects can be read and written at either version. (#69)
- **OpenShift deployment guide.** The docs now cover installing and running AIM Engine on OpenShift, with samples. See [OpenShift](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/openshift.md). (#44)
- **`spec.baseImageRef` on hand-authored profiles.** `AIMProfile` and `AIMClusterProfile` can declare the supported clean-runtime lineage used when ProfileSets or service overlays replace model weights.
- **Tolerations for inference pods.** Set `spec.tolerations` in an `AIMRuntimeConfig`, `AIMClusterRuntimeConfig` or `AIMService` to let inference pods onto tainted nodes. An AIMService's list replaces the runtime config's, a namespace runtime config's replaces the cluster's, and an empty list removes the inherited one. (#63)
- **Tolerations for model preparation Jobs.** The size-check, download and discovery Jobs get the runtime config's tolerations, and the adapter staging Jobs get the inference pod tolerations, so a model can start when every node that runs these Jobs has a taint. (#63)
- **Security contexts for inference pods.** Set `spec.podSecurityContext` and `spec.securityContext` in an `AIMRuntimeConfig`, `AIMClusterRuntimeConfig` or `AIMService` to run inference pods as non-root, for example in a namespace that enforces the Pod Security Standard `restricted`. An AIMService's value replaces the runtime config's, and a namespace runtime config's replaces the cluster's, as a whole. The API server refuses values that the `baseline` standard forbids, such as `privileged: true`, and all added capabilities and sysctls. Without these fields, inference pods do not change. (#85)
- **Autoscaled services under Pod Security `restricted`.** Set `spec.podMetricsCollector.provider: AIMEngine` in an `AIMService`, `AIMRuntimeConfig` or `AIMClusterRuntimeConfig` to have AIM Engine create the metrics collector sidecar instead of KServe. The sidecar runs without privilege escalation and drops all capabilities. The default stays `KServe`; set the cluster default with the Helm value `clusterRuntimeConfig.spec.podMetricsCollector.provider`. With `AIMEngine`, KServe's `opentelemetryCollector` settings no longer apply to AIMService predictors, and metrics go to the Helm value `scaleFromZero.receiverEndpoint`. See [Autoscaling sidecar](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/guides/restricted-pod-security.md#autoscaling-sidecar). (#90)

### Changed
- **Every AIMService is served through profiles.** Services with `spec.model.name` or `spec.model.image` no longer need the `aim.eai.amd.com/reconciler-pipeline: profile` annotation, and the operator ignores it. While you might roll back to v0.2.7, keep the annotation on existing services and add it to services you create after the upgrade; see [Rollback](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#rollback).
- **Image models are served natively.** Image AIMModels and AIMClusterModels record `status.imageMetadata`, `status.version` and `status.sourceType`, take their primary profile from the image's recommended deployments, and look up their runtime config without templates.
- **`spec.model.custom` is rejected.** A CRD validation rule rejects `spec.model.custom` on new AIMServices and on updates that add it. Create an AIMModel for the custom weights, or switch the service to one of its AIMProfiles; see [Replace unservable services](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#replace-unservable-services).
- **Template-era fields produce a warning.** AIMServices with `spec.template`, `spec.overrides` or `spec.model.custom`, and models with template-only fields, report a `TemplateFieldsIgnored` warning condition and event. It doesn't affect readiness and clears when the fields are removed.
- **Template-era status is cleared.** AIMServices drop `status.reconcilerPipeline`, `status.resolvedTemplate`, the template cache reference, and the `ModelReady`, `TemplateReady`, `CacheReady` and `MigrationRequired` conditions. Models drop their template-related conditions.
- **Fine-tune and auto-custom models produce no profiles.** Models with `spec.modelSources` and `spec.aimId`, such as fine-tunes and the models generated for inline custom services, no longer report `MigrationRequired`. The preflight's `models-without-native-path` check flags them; see [Replace models without a native path](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#replace-models-without-a-native-path).
- **Re-inspected image models can get a different primary profile.** Image models whose cached `status.imageMetadata` lacks the image labels are inspected again, and their primary profile then comes from the recommended deployments. Services already bound to a profile keep it.
- **`ImageMetadataReady=False` doesn't block a model.** When the registry can't be reached, image models report `ImageMetadataReady=False` and still become Ready once discovery and their profiles are Ready.
- **An AIMService isn't Ready during a predictor rollout.** While a new predictor revision isn't ready and the previous one still serves, the service reports `Ready=False` with reason `RolloutInProgress`, and its status stays `Running`. If the new revision crash-loops or exceeds its progress deadline, the reason becomes `RolloutStalled` and a Warning event is emitted.
- **Moving an AIMService to another AIMProfile deletes the old overlay.** When the predictor rollout finishes, the service deletes the Dedicated AIMProfileCache and overlay AIMProfile it created for the previous profile. Shared caches stay. See [Change a service's model](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/concepts/services.md#change-a-services-model).
- **Weight-replacing derivations use the exact base image reference.** Tags and digests are no longer truncated or synthesized. The operator maps the private producer prefixes in released images (`docker.io/silogenai`, `ghcr.io/silogen`) to `docker.io/amdenterpriseai` as built-in fallbacks. Configured mappings stay authoritative for private and air-gapped mirrors. The Helm chart does not add mappings to its default cluster RuntimeConfig.
- **Label propagation covers models that only derive profiles.** `AIMModel` and `AIMClusterModel` resources that set `spec.profiles` or `spec.derivedFrom` without `spec.image` or `spec.modelId` apply the runtime config's `labelPropagation` to their child profile sets. Before, those children got no propagated labels. (#73)
- **The model download Job has CPU and memory requests.** It had none, so the scheduler could place it on a node without free CPU or memory, and a namespace `LimitRange` set its values. The default is requests of `500m` CPU and `1Gi` memory, with no CPU or memory limit: a CPU limit throttles the download, and on NFS-backed volumes the page cache of the downloaded files can fill a memory limit and get the downloader `OOMKilled`. A `LimitRange` default limit still applies. Set `spec.artifact.downloadJobResources` in an `AIMRuntimeConfig` or `AIMClusterRuntimeConfig` to change the values; see [Download Job resources](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/concepts/caching.md#download-job-resources). (#89, #97)
- **Chart default `AIMClusterRuntimeConfig` renders at v1alpha2.** Helm updates the existing object in place; upgrade the CRDs before the operator.

### Deprecated
- **v1alpha1 `AIMArtifact`, `AIMRuntimeConfig`, `AIMClusterRuntimeConfig` and `AIMClusterModelSource`.** Applying these versions returns a deprecation warning that names `aim.eai.amd.com/v1alpha2`. They still apply in this release; the next release stops serving v1alpha1.
- **`AIMProfileCache.spec.requiresAdapterDisk` has no effect.** Existing caches and manifests that set it stay valid. An adapter-enabled AIMService now adds the adapter disk to the base model artifact itself. See [Deprecated `AIMProfileCache.spec.requiresAdapterDisk`](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#deprecated-aimprofilecachespecrequiresadapterdisk). (#74)

### Fixed
- **A LoRA service adds the adapter disk to an existing base model artifact.** A v1alpha2 AIMService with `spec.adapters` or `adapterMode: dynamic` no longer stays at `AdaptersReady=False` with reason `ParentLacksAdapterDisk` when a service without adapters created the Shared cache first. It adds `spec.adapterDisk` to that artifact without downloading the model again, and services already using the model PVC keep running. See [Storage and compatibility contract](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/guides/lora-adapters.md#storage-and-compatibility-contract). (#74)
- **Staged LoRA adapters are no longer downloaded again every 30 minutes.** Once the staging Job's TTL removed the finished Job, the adapter read `Pending` and was staged and downloaded again. A LoRA service could also switch to a new adapter disk before its adapters were staged there, for example when a Shared cache moved to a replacement artifact. The service now keeps mounting the previous disk, with `AdaptersReady=True` and reason `AdaptersStaging`, until its adapters are on the new one. The first upgrade to images that declare `download_filter` (#49) replaces unfiltered shared artifacts, so most LoRA deployments go through this once. See [Storage layout](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/guides/lora-adapters.md#storage-layout). (#75)
- **A service blocked by its Shared cache says why.** The service names the cache's failing condition (`DependenciesReachable`, `AuthValid` or `ConfigValid`) with its reason and message, and names the `aim.eai.amd.com/reconciliation-paused` annotation when the cache is paused. A Shared cache whose status lags its spec is reported as not yet processed instead of missing. Two Shared services with different caching env, storage class or runtime config no longer keep rewriting a stale Shared cache's spec. (#81)
- **Changing `overrides.aimId` replaces the derived profile.** `spec.aimId` is immutable, so an `AIMProfileSet` or `AIMClusterProfileSet`, including one created from `AIMModel.spec.profiles`, failed every reconcile after the override changed. The controller now deletes the derived profile and creates it again under the same name. While it is gone, a service that pins it by `spec.profile.name` reports `ProfileNotFound`. See [Source selection](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/concepts/profilesets.md#source-selection). (#66)
- **`spec.env` reaches every inference container.** The `spec.env` of an `AIMRuntimeConfig`, an `AIMClusterRuntimeConfig` and the `AIMService` itself now reaches the inference container. Before, `spec.profileOverrides.containerEnv` was the only way to set such a variable, and it creates an overlay profile that, with a Dedicated cache, downloads the model again. For literal values, the AIMService value wins over the profile `containerEnv`, which wins over the namespace runtime config, which wins over the cluster one. A `spec.env` entry replaces a profile `containerEnv` entry only when both are literal values and the `spec.env` value isn't empty; otherwise the profile value stays, without a warning. That includes a `valueFrom` entry such as a `secretKeyRef` for a name the profile sets. Operator-owned variables such as `AIM_PROFILE_ID` and the profile `engineEnv` win over all of them. Services that receive a new variable have their inference pods restart once after the upgrade. See [Inference container env](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/concepts/runtime-config.md#inference-container-env). (#87, #88)
- **Operator Jobs pass Pod Security `restricted`.** A namespace that enforces `restricted` refused the size-check, download, discovery and adapter Jobs. They now set the `RuntimeDefault` seccomp profile and drop all capabilities without privilege escalation, and the model discovery Job runs as UID 65532 instead of root. See the OpenShift note under Upgrade. (#84)
- **Refused predictor pods show in the AIMService status.** When the API server or an admission policy refuses a predictor pod, for example because of a LimitRange or ResourceQuota, the service is `Failed` with reason `PodCreationFailed` and the refusal text, instead of sitting in `Starting` with no message. It returns to `Starting` once a pod can be created. (#86)
- **A replaced predictor pod no longer fails its AIMService.** A rollout or scale-down deletes predictor pods, and a runtime that exits non-zero on SIGTERM leaves its pod `Failed` until it is gone. That used to mark the service `Failed` and fill its event budget, which could hide a later `RolloutStalled` warning. (#92)
- **Image models report registry errors by cause.** `ImageNotFound` (HTTP 404) and `InvalidImageReference` block the model. `ImagePullAuthFailure` (HTTP 401 or 403) sets `AuthValid=False` while discovery still runs. Image models back off on failed reconciles instead of retrying every 2 s. A registry answer of HTTP 401, 403 or 404 is reused for a minute, and other registry failures for 15 minutes, so a fix can take that long to show.
- **Models without profiles say so.** A model whose spec produces no AIMProfiles reports `ProfilesAvailable=False` with reason `NoDeployableProfiles`, and services that resolve through it report `ModelHasNoProfiles`.
- **Removing autoscaling deletes the KEDA ScaledObject.** After `minReplicas`, `maxReplicas` and `spec.autoScaling` are all unset, AIM Engine deletes the ScaledObject it created and removes the `HPAReady` condition. Before, KEDA kept scaling the predictor against the fixed replica count. The ScaledObject is kept while any of the three is set.
- **`PodMetricsForwarded` condition.** The metrics collector forwards only the metrics listed in `metricNames`. A metric that sets `query` without `metricNames` receives no data, so the service now shows the informational condition `PodMetricsForwarded=False` with reason `QueryMetricsNotListed`. The condition does not affect `Ready`.
- **Runtime lineage fixes.** Missing runtime lineage reports `BaseImageUnresolved` instead of `InvalidProfileOverrides`. Service overlay profiles record the canonical lineage consistently in `spec.baseImageRef` and the `aim.eai.amd.com/base-image` annotation. Cached v1alpha1 image metadata is re-inspected to recover `AIM_BASE_IMAGE_REF`. (#46)
- **Profiles derived by a standalone `AIMProfileSet` or `AIMClusterProfileSet` carry the `aim.eai.amd.com/source-model` label.** They had none, so an AIMService with only `spec.model.name`, as the AI Workbench creates, failed with `ProfileNotFound` when the set's profiles were the only ones for its hardware, for example MI308X profiles derived from MI300X ones. A derived profile now gets the label of the AIM(Cluster)Model its source came from, unless the set has its own `source-model` label or overrides `aimId`, `modelId` or `modelSources`. The model must have the profile's scope: an `AIMClusterProfileSet` labels copies of AIMClusterModel profiles, and an `AIMProfileSet` labels copies of AIMModel profiles from its namespace. An `AIMProfileSet` doesn't label its copies of AIMClusterModel profiles, because they would replace the model's own AIMClusterProfiles for the namespace's services, even on hardware the cluster doesn't have. A set with `spec.sourceRef` doesn't label its copies either, even when the ConfigMap is a model's discovery cache; select the model with `selector.modelRef` instead, or label the set itself. Existing derived profiles get the label on the set's next reconcile, and failed services then select them without being recreated.
- **ProfileSet controllers no longer requeue every set on RuntimeConfig status-only updates.**
- **Discovery Jobs that can't pull their image release the discovery slots.** The operator deletes the Job and backs off with reason `DiscoveryImagePullFailed`: right away for an auth or not-found error, and after 10 minutes for other pull errors. A discovery Job that hasn't finished after an hour fails.

### Upgrade
- **Upgrade from v0.2.7 or later.** Upgrade older releases to the latest 0.2.x release first and let it reconcile your resources; see [Minimum version](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#minimum-version).
- **Run the upgrade preflight first.** Download `upgrade-preflight.sh` from this release, fix what it reports, then upgrade the CRDs before the operator; see [Run the upgrade preflight](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#run-the-upgrade-preflight) and [Migration window](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#migration-window).
- **OpenShift: grant `nonroot-v2` before upgrading.** The operator's Jobs now set a seccomp profile, which `anyuid` refuses, and the restricted SCC refuses their fixed UIDs. Grant the built-in `nonroot-v2` SCC to the service accounts that run them, such as `default` in model namespaces and the operator namespace.
- **Dedicated template-cache weights are downloaded again.** Moving a service whose template cache is Dedicated creates an AIMProfileCache that downloads the weights again. Shared caches are adopted without a download. See [Cache outcomes](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#cache-outcomes).
- **Helm fallback for the template CRDs.** Upgrading the CRDs chart deletes the template CRDs. If you can't delete every template object first, annotate them with `helm.sh/resource-policy=keep` and remove them by hand afterwards; see [Remove the template CRDs](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#remove-the-template-crds).
- **Operator ClusterRole changes.** The operator needs `get`, `list` and `watch` on `apps` Deployments in all namespaces and no longer covers the template kinds. If you manage its RBAC yourself, grant this before upgrading, or the AIMService controller's cache sync times out and the operator exits. `install.yaml` drops the nine template ClusterRoles (`aim-engine-aimservicetemplate-admin-role` through `aim-engine-aimtemplatecache-viewer-role`); `kubectl apply` doesn't delete them, so remove them once nothing binds to them.
- **Some namespaces refuse download Pods.** A namespace with a `LimitRange` default CPU limit below `500m` or default memory limit below `1Gi`, or a `ResourceQuota` without room for these requests, refuses the new download Pods, and the artifact doesn't download. Set `downloadJobResources` in the runtime config to values the namespace admits, or to `{}` to keep the previous behavior; see [Resources of the model download Job](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#resources-of-the-model-download-job).
- **Autoscaled services with `podMetricsCollector.provider: AIMEngine` or `spec.servingAPI: LLMInferenceService`.** This applies if you set the provider, and to autoscaled services with `spec.servingAPI: LLMInferenceService`, whose collector AIM Engine always creates, even with the default `KServe` provider; see [Metrics collector for autoscaled services](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#metrics-collector-for-autoscaled-services). Install the OpenTelemetry Operator, or restart AIM Engine after installing it, because AIM Engine checks for the `OpenTelemetryCollector` API only at startup. Check ResourceQuotas in those namespaces, since each predictor requests `200m` CPU and `512Mi` memory for the sidecar. If you changed KServe's `metricReceiverEndpoint`, set the Helm value `scaleFromZero.receiverEndpoint` to match.
- **Check GitOps manifests.** Change v1alpha1 AIMService, AIMModel and AIMClusterModel manifests in GitOps repositories, charts and scripts to v1alpha2, and replace template objects with profiles, before upgrading. Helm can't upgrade or uninstall a release whose stored manifest still has v1alpha1 objects of these kinds; see [Update v1alpha1 manifests](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#update-v1alpha1-manifests).
- **Rollback has limits.** Rolling back to v0.2.7 restores the template pipeline, but not template objects deleted before the rollback or Dedicated weights. Before you roll back, annotate services without `spec.profile`, set `discovery.createServiceTemplates: false` on image models, and delete the leftover AIMModels generated for `spec.model.custom`. On v0.2.7, deleting an AIMArtifact or AIMClusterModelSource leaves behind the PVCs, adapters and discovered models whose owner references this release moved to v1alpha2. See [Rollback](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#rollback) and [Rollback limits](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#rollback-limits).
- **KServe v0.20 is optional.** InferenceService serving still works on KServe v0.16.1 and later, and existing AIMServices keep `spec.servingAPI: InferenceService`. To serve through an LLMInferenceService, upgrade the KServe CRDs and the controller chart (renamed from `kserve` to `kserve-resources` in v0.17), install the LLMInferenceService controller, and restart AIM Engine so it detects the new CRDs. See [KServe v0.20 and LLMInferenceService support](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#kserve-v020-and-llminferenceservice-support). (#67)
- **A model source that gains a `downloadFilter` is downloaded again.** The cache keeps serving the current artifact until the new one is Ready, and the namespace needs storage for both copies. Artifacts downloaded through a runtime config filter, including the `downloadFilter: {}` workaround, are not reused. See [Download filters declared by AIM images](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.8/docs/docs/admin/upgrading.md#download-filters-declared-by-aim-images). (#49)

## [0.2.7] - 2026-10-08

### Added
- **Template-to-profile migration.** Existing template-based services keep running after upgrading, and resources that still use the template API now show a `MigrationRequired` condition. A new `aim-template-migration` tool plans the move to profile-based serving and applies it without restarting running models. It is a dry run unless you pass `--commit`. See `docs/docs/admin/template-migration.md`. (#197)
- **Private CA certificates.** Set `spec.additionalCABundleRef` in a runtime config to a ConfigMap containing your CA certificates. Inference pods and download jobs will trust them alongside the standard public roots, which helps in air-gapped clusters with internal Hugging Face or S3 endpoints. (#199)
- **More flexible profile derivation.** Profile sets and `AIMModel.spec.profiles` can now derive from any profile in a model's discovery catalog, even when the cluster has no hardware matching that source profile. For example, you can derive partitioned-GPU profiles for your cluster from a model that only ships unpartitioned profiles. Existing derived profile names are preserved. (#201, #203)
- **Chained derivations.** Set `outputPolicy.copyable: true` on a profile set or model to let other derivations build on its profiles. (#211)

### Changed
- **Upgrade the CRDs chart before the operator.** Upgrade `aim-engine-crds`, wait for the CRDs to be `Established`, then upgrade `aim-engine`. (#197)

### Fixed
- The `aim-engine-crds` Helm chart can be installed and upgraded again; it had grown past Kubernetes' 1 MiB release limit. As a side effect, `kubectl explain` now shows shortened field descriptions. (#206)
- Services deployed by image (`spec.model.image`) no longer get stuck in `Starting` after their model cache is ready. (#208)

### Known limitations
- `aim-template-migration` is not yet intended for production. Services using a Dedicated cache must be migrated manually, and there is no rollback.
- Changes to the CA ConfigMap only take effect when pods are recreated.

## [0.2.6] - 2026-09-15

### Added
- **NVIDIA GPU serving end to end.** `AIMProfile`/`AIMClusterProfile` gain `spec.acceleratorVendor` (`amd` | `nvidia`), which resolves both the node-affinity term (`feature.node.kubernetes.io/aim-accelerator.vendor.GPU.<VENDOR>`) and the device-plugin resource (`amd.com/gpu` vs `nvidia.com/gpu`). A generic NVIDIA profile can omit `acceleratorModel` and match any NVIDIA GPU node. Empty vendor keeps the previous AMD behaviour, so existing profiles are unaffected. The accelerator detector's vendor labels, previously published for discovery only, are now consumed by the operator. `acceleratorVendor` is also available on profile selectors and on `AIMService.spec.profile.overrides`.
- **Direct upstream vLLM runtime contract.** A profile with `acceleratorVendor: nvidia` and `engine: vllm` is projected as a `vllm serve` invocation against the mounted artifact — AIM Engine generates the model path, `--served-model-name`, `--host`, `--port` and `--tensor-parallel-size`, promotes `engineEnv` to container env, and forces Hugging Face offline mode. `engineArgs` becomes optional tuning. These runtimes expose vLLM's native OpenAI API and do not declare KServe protocol v2. AMD AIM images keep their baked entrypoint and the existing AIM-runtime env contract.
- **Generated-profile model onboarding (`spec.modelId`).** A v1alpha2 `AIMModel`/`AIMClusterModel` can be onboarded by model identity instead of by image; profiles are generated from `AIMRuntimeConfig` `spec.model.profileGeneration.fallbacks` matched against observed cluster hardware. `aimId` defaults to `modelId` and weights default to `hf://<modelId>`, both overridable (`spec.aimId`, `spec.source`). `spec.accelerator` requests the hardware shape (`count`, `vendor`, `model`, `partitioningMode`); `count` drives both the device request and tensor-parallel size and defaults to 1. Reported as `status.kind: Generated` with `status.profileGeneration.strategy` (`RuntimeFallback` today) so a future AMD catalog lookup can be added without reclassifying existing models. Profiles carry `profile-origin: generated`. **This flow does not yet perform an AMD catalog lookup** — AMD catalog onboarding remains the image-backed Official flow.
- **Out-of-the-box NVIDIA model-ID runtime policy.** Helm now installs a chart-managed `AIMClusterRuntimeConfig/default` containing a generic NVIDIA vLLM fallback. The fallback omits generic CPU/memory requests, remains truthfully `unoptimized`, and uses `autoSelectionPolicy: any` so it is selected only when no optimized profile matches and the service did not explicitly set `minimumType`. It can be overridden or disabled when a platform manages its own runtime policy.
- **Static model declarations on `AIMClusterModelSource`** via `spec.models[]` (`modelId`, optional `aimId`, `source`, `accelerator`), which can be combined with `filters` or `images`. Declared models materialize as v1alpha2 `AIMClusterModel` resources — v1alpha1 CEL rejects `spec.modelId`, so only this path uses the v1alpha2 client; registry discovery continues to write v1alpha1 unchanged. Unlike discovered images, models a source owns are kept in sync with their declaration; neither kind is ever deleted.
- `make install-nvidia-dependencies` installs the NVIDIA Kubernetes device plugin and its bundled NFD (`hack/nvidia/`). Host driver, container toolkit and `nvidia` RuntimeClass must already exist.
- **`s3://` artifact downloads rewritten on boto3**, replacing the `s3cmd` shell path. Credentials now resolve through the standard boto3 chain when `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` are unset, so IRSA, EKS Pod Identity, ECS task roles, EC2 instance profiles, shared profiles and credential processes work for the first time. Note that download Jobs run under the namespace's `default` ServiceAccount, so IRSA and Pod Identity require annotating it. New `AIM_S3_*` env knobs tune addressing style, signature version, region and multipart concurrency. (#158)
- **Anonymous (unsigned) S3 access** for public buckets, requested explicitly with `AIM_S3_ANONYMOUS=true` or by setting a credential variable to `anonymous`. Omitting the credentials instead means "resolve them from the environment" — it is not read as a public bucket, because every role-based credential source deliberately leaves those variables unset. Partial credentials, and a real key combined with an `anonymous` sentinel, are now rejected with a specific error instead of silently falling back to unsigned requests. (#158)

### Changed
- **CRDs must now be installed with `kubectl apply --server-side`.** The v1alpha2 schemas exceed the 262144-byte annotation limit that client-side apply relies on. `make install`, the README and the installation guide are updated. Existing client-side-applied installs are migrated automatically by kubectl; if CRDs are also managed by the Helm CRD chart, verify there is no field-manager conflict before upgrading.
- `AIMClusterModelSource` now watches v1alpha2 `AIMClusterModel`. v1alpha2 is the storage version, so this observes the same objects as before.
- **`AIMArtifact` events now reach every `AIMTemplateCache` referencing the artifact**, not just the cache that created it. Caches are indexed by `status.artifacts[].name`; the creator-label path is retained for newly created artifacts and legacy caches. Shared artifacts previously left non-creator caches stuck until their next resync.
- **`s3://` downloads against a custom `AWS_ENDPOINT_URL` now sign with Signature V4 by default**, where the previous `s3cmd`-based downloader forced Signature V2. Backends that only accept V2 need `AIM_S3_SIGNATURE_VERSION=s3`. (#158)

### Fixed
- Runtime projection now preserves the last-known cache mount when artifact listing or cache readiness is temporarily unknown, instead of interpreting the outage as cache absence. Initial force-owned projection applies the ConfigMap before the consuming runtime and stops on the first failure.
- Runtime profile ConfigMaps now reproduce the source profile's versioned YAML contract instead of always emitting a fixed union of known fields. AIM Engine keeps one canonical `AIMProfile` API, records the source codec and field presence, preserves unmodeled metadata/top-level extensions, and propagates that contract through profile-set/custom-model derivation, service overlays, and eager/lazy projection without parsing image tags. Generated and hand-authored profiles default to the strict canonical schema.
- `AIM_S3_LOG_LEVEL=DEBUG` now increases only downloader-package verbosity; botocore, boto3, s3transfer, urllib3, and the process root remain at `WARNING`, preventing SDK wire logs from emitting signed headers or temporary credential responses.
- S3 object transfers now verify every downloaded object's listed size before atomic publication, so truncated or partial transfers are never published.
- Typed S3 connections now separate administrator RuntimeConfig environment from artifact-level environment. RuntimeConfig can still select infrastructure proxies and credential providers, while `AIMArtifact.spec.env` is limited to validated downloader tuning; proxy, process, trust, and credential-source overrides are rejected with `ConfigValid=False`.
- Generated-model `NoCompatibleRuntime` conditions and warning events now explain why each configured fallback was rejected, including missing accelerator labels, model/request mismatches, and insufficient per-node resources such as `nvidia.com/gpu requested 1, allocatable 0`. Diagnostics are bounded for large clusters instead of collapsing every mismatch into the generic "no runtime matches" message.
- S3 authentication failures are now classified as auth errors rather than an invalid spec. `AccessDenied` and botocore's "Unable to locate credentials" matched none of the existing patterns, so a credentials problem surfaced as `ConfigValid=False`/`InvalidSpec` and pointed at the artifact's `sourceUri`. Missing buckets and empty prefixes still classify as source problems. (#158)

### Known limitations
- ServingRuntime and ConfigMap projection updates are eventually consistent; Kubernetes does not provide a transaction across the pair.
- ConfigMap-only profile changes do not guarantee a KServe pod rollout. Restart affected predictor pods when the serving process must reload configuration immediately.
- Out-of-band mutation of generated `aim-*` runtimes or their same-name ConfigMaps is unsupported. Server-side apply can reclaim desired fields but does not necessarily prune extra fields owned by another manager.
- Retained model-slug aliases are best-effort while their profile is unprojectable or model-slug election is disabled; they can retain a previous revision or winner until projectability or election resumes.

## [0.2.5] - 2026-07-09

### Added
- **v1alpha2 API (`aim.eai.amd.com/v1alpha2`)** — new `AIMModel`/`AIMClusterModel`, `AIMProfile`/`AIMClusterProfile`, `AIMProfileSet`/`AIMClusterProfileSet`, and `AIMProfileCache` resources, introducing a profile-based deployment path alongside the existing template path. `AIMService` can resolve a profile by `name` or by `selector`. (#111, #122)
- **LoRA adapter serving** — `AIMArtifact` gains `spec.type: model|adapter` and a shared ReadWriteMany adapter disk (`spec.adapterDisk`) on the base-model artifact; `AIMService.spec.adapters` plus `spec.adapterMode` (`static`/`dynamic`) serve adapters, with dynamic mode hot-loading/unloading without restarting the pod. (#130)
- **Scale-to-zero** — set `AIMService.spec.minReplicas: 0` to idle a service to zero replicas and reactivate on the next request via KEDA. Adds `spec.autoScaling.pollingInterval` and `spec.autoScaling.cooldownPeriod`, a memory-derived cooldown heuristic, and a chart-managed gateway-metrics OpenTelemetry collector. Requires routing to be enabled. (#117)
- **GPU partitioning (ADR-009a/009b)** — profiles can target GPU partition slices via `acceleratorPartitioningMode`; the accelerator detector now publishes current partition state as NFD labels. (#120)
- Server-side field-selector filtering of profiles by model architecture: `spec.aimId` is a selectable field on `AIMProfile`/`AIMClusterProfile` (e.g. `kubectl get aimprofile --field-selector spec.aimId=qwen/qwen3-32b`). (#133)
- Expanded `AIMService.spec.profileOverrides` (v1alpha2): override `modelSources`, `acceleratorModel`, `acceleratorCount`, `acceleratorPartitioningMode`, and `engineEnv`, and merge `containerEnv`/`engineArgs` onto a referenced profile without forking it.
- Helm: `manager.artifactDownloaderImage` install-time override, an optional `clusterModelSource` block for cluster-wide model discovery, and a `scaleFromZero` tuning block.

### Changed
- **Minimum supported Kubernetes version raised to 1.32**, required for the `CustomResourceFieldSelectors` feature (GA in 1.32) that backs the new profile selectable field.
- Serving containers now derive their `ImagePullPolicy` from the image tag (`Always` for `:latest`/tagless, `IfNotPresent` for versioned/digest tags) instead of always pulling, matching kubelet defaults and allowing pre-loaded (e.g. `kind load`) images to be used.
- Template selection now uses a minimum-type floor instead of manual selection. (#139)
- Autoscaling specs are validated more strictly: an empty `autoScaling` block and under-specified metric/target entries are now rejected by CEL.
- `acceleratorCount` now matches guaranteed CPU QoS for EPYC CPU profiles. (#134)

### Deprecated
- v1alpha1 `AIMModel` and `AIMClusterModel` are deprecated in favor of their v1alpha2 equivalents. They still function (with a deprecation warning) but are scheduled for removal — the v1alpha1 reconciliation logic will be deleted in a future release and these resources will no longer be served. Plan your migration to v1alpha2 now. (#111)

### Fixed
- Inference route auth bypass on multi-listener gateways (EAI-6951): generated HTTPRoutes are now pinned to the configured `spec.routing.hostnames`, and a routing-enabled service on a Gateway with more than one listener now requires a hostname — without one no route is created and the service reports `ConfigValid=False`/`RouteHostnameRequired`. Single-listener gateways are unaffected. (#142)
- Empty `AIMService` profile name is now treated as omitted rather than a validation error. (#151)
- Eliminated AIMClusterModelSource/AIMModel reconcile error loops. (#131)
- Prevented AIMClusterModelSource from hammering the registry. (#123)
- Fixed v1alpha2 cache download token handling. (#140)
- Keep the optimized image when profile derivation leaves weights unchanged. (#136)
- Allow zero-byte files in download verification. (#105)
- Delete stale `*.lock` files on cleanup. (#135)
- Artifact downloader: install `click` so the HuggingFace CLI runs (#127), and emit a warning if the disk-usage call hangs in the stall detector (#154).
- v1alpha2 AIMService endpoint allows updating an existing v1alpha1 object. (#122)
- Removed the API version from the controller name. (#153)

## [0.2.4] - 2026-05-26

### Added
- `aimId`-based template matching for fine-tuned models — specify `spec.aimId` and `spec.modelSources` on an AIMModel and the controller automatically finds matching official templates, filters by version policy, and creates copies with custom weight sources baked in. No `customTemplates` or `custom.hardware` required.
- `spec.aimId` field on AIMModelSpec for identifying the base model family when onboarding fine-tuned weights.
- `spec.custom.versionPolicy` field on AIMCustomModelSpec (`pinned`, `latest`, `any`) for controlling which template versions are matched.
- `status.version` field on AIMServiceTemplateStatus, populated from the owning model's image tag during reconciliation.
- E2E tests for fine-tuned model flows: pinned version matching, no-match negative case, and cluster-to-namespace cross-scope matching (`tests/e2e/aimmodel/fine-tuned/`).
- Support for AMD Radeon Pro W7900 and Radeon AI Pro R9700 as first-class GPU targets in AIMModel and AIMServiceTemplate, including device-ID node affinity and GPU-preference ranking (ranked below all Instinct models).
- Discovery jobs now also emit `AIM_ACCELERATOR_MODEL` / `AIM_ACCELERATOR_COUNT` alongside the legacy `AIM_GPU_*` variables, and accept `accelerator_*` fields in profile metadata, so v1alpha1 works against AIM images that use the newer accelerator-oriented schema.

### Changed
- Controller image and Helm/CRDs OCI charts now publish to `docker.io/amdenterpriseai/*` instead of `ghcr.io/silogen/*`; the chart's `manager.image.repository` defaults to `docker.io/amdenterpriseai/aim-engine` (#114).
- `manager.imagePullSecrets` default renamed from `regcred` to `dockerhub-regcred`;

### Fixed
- Tilt dev deployment uses `Recreate` strategy to prevent pod restart deadlocks caused by RWO PVC contention during rolling updates.

## [0.2.2] - 2026-03-20

### Added
- Artifact storage quota enforcement with configurable cluster-wide and per-namespace limits via `artifactStorageQuota` in RuntimeConfig (#60)
- Automatic artifact eviction when storage quota is exceeded, with priority-based ordering via `retentionPriority` and `defaultRetentionPriority` (#60)
- Eviction protection annotation (`aim.eai.amd.com/eviction-protected`) to exempt specific artifacts from automatic eviction (#60)
- Download filter support (`downloadFilter`) on AIMArtifact and RuntimeConfig to control which files are included/excluded during HuggingFace downloads — subdirectory files are now excluded by default (#56)
- Custom profile support for AIMServiceTemplate and AIMModel custom templates — define inline engine args and env vars without needing a pre-built AIM image (#61)
- `priorityClassName` field on AIMService to set Kubernetes PriorityClass on inference pods (#50)
- AIMService annotations are now included in generated HTTPRoutes, with service annotations taking precedence over runtime config annotations (#55)
- Template health checks surfaced in AIMService status with selection reason and message (#31)

### Changed
- Artifact downloader image version is now set at build time via ldflags to match the release tag, replacing the hardcoded default (#15)
- Runtime status replica fields (`currentReplicas`, `desiredReplicas`, `minReplicas`, `maxReplicas`) are now always reported, including zero values on startup (#58)
- AIMService status remains `Running` while scaling when ready pods still exist, using new `RuntimeScaling` reason (#59)
- Cache status messages now propagate root cause from template cache conditions instead of generic strings (#53)
- CI workflows updated: artifact downloader builds on tags with configurable version input, publish-main workflow for package repository (#15, #57)

### Fixed
- Environment variable expansion and kustomize build overwrite bug resolved (#49)

## [0.2.0] - 2026-02-20

Initial public release of AIM Engine — a Kubernetes operator for deploying AI inference workloads on AMD Instinct GPUs.

## Highlights

- **Declarative inference deployment** — Deploy production-ready endpoints with a single `AIMService` resource. The operator handles model resolution, template selection, KServe InferenceService creation, and HTTP routing.
- **Built for optimized AIM images** — Pre-built containers packaging open-source models tuned for AMD Instinct GPUs with optimized serving runtimes.
- **Automatic model catalog** — Discover AIM images from container registries with wildcard filters, version constraints, and periodic sync.
- **Smart template selection** — Multi-stage algorithm selects the optimal runtime profile based on GPU availability, precision, and optimization metric.
- **Model caching** — Pre-download model weights to shared PVCs. Shared and Dedicated modes control lifecycle and reuse.
- **Multi-protocol downloads** — HuggingFace downloads with configurable protocol fallback (XET, HF_TRANSFER, HTTP).
- **Gateway API routing** — HTTPRoute creation with customizable path templates.
- **KEDA autoscaling** — Scale on OpenTelemetry metrics from the vLLM runtime.
- **Multi-tenancy** — Namespace and cluster-scoped resource variants with resolution order and label propagation.

## Custom Resources

| CRD | Scope | Purpose |
|-----|-------|---------|
| `AIMService` | Namespace | Inference endpoints |
| `AIMModel` / `AIMClusterModel` | NS / Cluster | Model catalog |
| `AIMServiceTemplate` / `AIMClusterServiceTemplate` | NS / Cluster | Runtime profiles |
| `AIMRuntimeConfig` / `AIMClusterRuntimeConfig` | NS / Cluster | Defaults and routing |
| `AIMClusterModelSource` | Cluster | Registry discovery |
| `AIMArtifact` | Namespace | Model downloads |
