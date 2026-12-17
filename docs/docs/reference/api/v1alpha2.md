# API Reference

## Packages
- [aim.eai.amd.com/v1alpha2](#aimeaiamdcomv1alpha2)


## aim.eai.amd.com/v1alpha2

Package v1alpha2 contains API Schema definitions for the aim v1alpha2 API group.

### Resource Types
- [AIMArtifact](#aimartifact)
- [AIMArtifactList](#aimartifactlist)
- [AIMClusterModel](#aimclustermodel)
- [AIMClusterModelList](#aimclustermodellist)
- [AIMClusterModelSource](#aimclustermodelsource)
- [AIMClusterModelSourceList](#aimclustermodelsourcelist)
- [AIMClusterProfile](#aimclusterprofile)
- [AIMClusterProfileList](#aimclusterprofilelist)
- [AIMClusterProfileSet](#aimclusterprofileset)
- [AIMClusterProfileSetList](#aimclusterprofilesetlist)
- [AIMClusterRuntimeConfig](#aimclusterruntimeconfig)
- [AIMClusterRuntimeConfigList](#aimclusterruntimeconfiglist)
- [AIMModel](#aimmodel)
- [AIMModelList](#aimmodellist)
- [AIMProfile](#aimprofile)
- [AIMProfileCache](#aimprofilecache)
- [AIMProfileCacheList](#aimprofilecachelist)
- [AIMProfileList](#aimprofilelist)
- [AIMProfileSet](#aimprofileset)
- [AIMProfileSetList](#aimprofilesetlist)
- [AIMRuntimeConfig](#aimruntimeconfig)
- [AIMRuntimeConfigList](#aimruntimeconfiglist)
- [AIMService](#aimservice)
- [AIMServiceList](#aimservicelist)



#### AIMArtifact



AIMArtifact is the Schema for the artifacts API



_Appears in:_
- [AIMArtifactList](#aimartifactlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMArtifact` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMArtifactSpec](#aimartifactspec)_ |  |  |  |
| `status` _[AIMArtifactStatus](#aimartifactstatus)_ |  |  |  |


#### AIMArtifactList



AIMArtifactList contains a list of AIMArtifact





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMArtifactList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMArtifact](#aimartifact) array_ |  |  |  |


#### AIMClusterModel



AIMClusterModel is the Schema for cluster-scoped v1alpha2 AIM model resources. See AIMModel (api/v1alpha2/aimmodel_types.go) for the rationale of the CEL rules below — AIMClusterModel mirrors the namespace-scoped contract.



_Appears in:_
- [AIMClusterModelList](#aimclustermodellist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterModel` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMModelSpec](#aimmodelspec)_ |  |  |  |
| `status` _[AIMModelStatus](#aimmodelstatus)_ |  |  |  |


#### AIMClusterModelList



AIMClusterModelList contains a list of AIMClusterModel.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterModelList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMClusterModel](#aimclustermodel) array_ |  |  |  |


#### AIMClusterModelSource



AIMClusterModelSource automatically discovers and syncs AI model images from container registries.



_Appears in:_
- [AIMClusterModelSourceList](#aimclustermodelsourcelist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterModelSource` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMClusterModelSourceSpec](#aimclustermodelsourcespec)_ |  |  |  |
| `status` _[AIMClusterModelSourceStatus](#aimclustermodelsourcestatus)_ |  |  |  |


#### AIMClusterModelSourceList



AIMClusterModelSourceList contains a list of AIMClusterModelSource.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterModelSourceList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMClusterModelSource](#aimclustermodelsource) array_ |  |  |  |


#### AIMClusterProfile



AIMClusterProfile is the Schema for cluster-scoped AIM profiles. Cluster profiles are visible across all namespaces. They can be created manually or, in the future, automatically during model discovery by a v1alpha2 model controller. Unlike namespace-scoped AIMProfiles, cluster profiles do not support caching configuration since caches are namespace-scoped.

Deployable profiles have both aimId and modelSources populated; base profiles (custom-model derivation source material) have neither. Mixed (one of the two set) is rejected to keep status.deployable derivable from spec.



_Appears in:_
- [AIMClusterProfileList](#aimclusterprofilelist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterProfile` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMClusterProfileSpec](#aimclusterprofilespec)_ |  |  |  |
| `status` _[AIMProfileStatus](#aimprofilestatus)_ |  |  |  |


#### AIMClusterProfileList



AIMClusterProfileList contains a list of AIMClusterProfile.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterProfileList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMClusterProfile](#aimclusterprofile) array_ |  |  |  |


#### AIMClusterProfileSet



AIMClusterProfileSet is the Schema for cluster-scoped profile derivation resources.



_Appears in:_
- [AIMClusterProfileSetList](#aimclusterprofilesetlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterProfileSet` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMProfileSetSpec](#aimprofilesetspec)_ |  |  |  |
| `status` _[AIMProfileSetStatus](#aimprofilesetstatus)_ |  |  |  |


#### AIMClusterProfileSetList



AIMClusterProfileSetList contains a list of AIMClusterProfileSet.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterProfileSetList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMClusterProfileSet](#aimclusterprofileset) array_ |  |  |  |


#### AIMClusterProfileSpec



AIMClusterProfileSpec defines the desired state of a cluster-scoped AIMClusterProfile.



_Appears in:_
- [AIMClusterProfile](#aimclusterprofile)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `aimId` _string_ | AimId is the model architecture identifier (e.g., "qwen/qwen3-32b"). Primary matching axis for profile selection and custom weight onboarding. AimId is required for deployable profiles. Iteration 1 producers always emit deployable profiles, so AimId is effectively required there. Empty AimId is reserved for base profiles emitted by base-image discovery (custom-model derivation source material), which are not deployable until derived. Once set, AimId is immutable. |  | Optional: \{\} |
| `modelId` _string_ | ModelId is the specific model / HuggingFace URI (e.g., "qwen/qwen3-32b-fp8"). Determines the cache path (/workspace/cache/\{modelId\}) and serves as a secondary discriminator for custom weight matching. |  | Optional: \{\} |
| `profileId` _string_ | ProfileId is the on-disk profile identifier from the AIM image (e.g., "vllm-mi300x-fp8-tp1-latency"). Populated during discovery to link this CRD back to the profile YAML inside the container. Runtime projection retains this identifier as the mounted YAML filename. Not required for manually created profiles, which receive an engine-aware generated filename when omitted. |  | Optional: \{\} |
| `engine` _string_ | Engine identifies the inference engine (e.g., "vllm", "vllm_omni"). |  | Optional: \{\} |
| `variant` _string_ | Variant distinguishes profiles that share the same engine, accelerator, precision, count, and metric but use a different runtime recipe (for example, "usp4"). Discovered profiles preserve metadata.variant here so the projected profile YAML and filename retain the image's identity. |  | Pattern: `^[a-z][a-z0-9-]*$` <br />Optional: \{\} |
| `metric` _[AIMMetric](#aimmetric)_ | Metric is the optimization target for this profile. |  | Enum: [latency throughput] <br />Optional: \{\} |
| `precision` _[AIMPrecision](#aimprecision)_ | Precision is the numeric precision used by this profile. |  | Enum: [fp4 fp8 fp16 fp32 fp64 bf16 int4 int8] <br />Optional: \{\} |
| `type` _[AIMProfileType](#aimprofiletype)_ | Type indicates the optimization level. Hierarchy: optimized > general > preview > unoptimized. |  | Enum: [optimized general preview unoptimized] <br />Optional: \{\} |
| `autoSelectionPolicy` _[AIMProfileAutoSelectionPolicy](#aimprofileautoselectionpolicy)_ | AutoSelectionPolicy controls which optimization tiers may participate in automatic selection when the AIMService does not explicitly set minimumType. "optimized" applies the implicit optimized floor. "any" permits the profile to participate in a second selection pass regardless of its type, but only when no optimized candidate matched. It never overrides an explicitly authored minimumType. Explicit spec.profile.name resolution is unaffected. | optimized | Optional: \{\} |
| `primary` _boolean_ | Primary marks this as a default/recommended profile. When true, the profile is advertised for standard deployment and copied automatically for custom weight models. Defaults to false when not specified. | false |  |
| `manualSelectionOnly` _boolean_ | ManualSelectionOnly is DEPRECATED and no longer honored by the resolver. It was a binary gate excluding a profile from automatic AIMService selection. Optimization-tier consent is now expressed through the graded `type` hierarchy combined with the selector's `minimumType` floor, while eligibility for implicit any-tier automatic selection is expressed through `autoSelectionPolicy`. The field is retained for backward compatibility (existing objects and aim-build profile YAMLs still set it) but has no effect on selection; it will be removed in a future API version. Deprecated: superseded by `type`, selector `minimumType`, and `autoSelectionPolicy`; ignored by the resolver. | false |  |
| `engineArgs` _[JSON](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#json-v1-apiextensions-k8s-io)_ | EngineArgs contains inference engine CLI arguments as a free-form JSON object. Passed to the inference engine (e.g., vLLM) at startup. |  | Schemaless: \{\} <br />Optional: \{\} |
| `engineEnv` _object (keys:string, values:string)_ | EngineEnv contains environment variables for the inference engine subprocess. Applied via os.execv, distinct from container-level ContainerEnv. |  | Optional: \{\} |
| `acceleratorVendor` _[AcceleratorVendor](#acceleratorvendor)_ | AcceleratorVendor selects the vendor-specific device-plugin resource and vendor node label used for this profile. A generic NVIDIA profile can set this to "nvidia" without declaring an acceleratorModel; AIM Engine then requests nvidia.com/gpu and matches NVIDIA GPU nodes of any model. Empty preserves the legacy AMD behavior for profiles created before this field existed. |  | Optional: \{\} |
| `acceleratorModel` _string_ | AcceleratorModel is the accelerator identifier for node selection. Maps to a node label key using the Exists operator:<br />feature.node.kubernetes.io/aim-accelerator.\{value\}: Exists<br />Supports both specific models (e.g., "MI300X") and architecture-level fallbacks (e.g., "EPYC_ZEN5") — the AcceleratorDetector labels nodes with all applicable identifiers. |  | MaxLength: 63 <br />Pattern: `^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$` <br />Optional: \{\} |
| `acceleratorType` _[AcceleratorType](#acceleratortype)_ | AcceleratorType determines the resource derivation strategy: gpu or cpu. AIM Engine computes default resource requests from this field combined with AcceleratorCount and cluster-level configuration. |  | Enum: [gpu cpu] <br />Optional: \{\} |
| `acceleratorCount` _integer_ | AcceleratorCount is the number of accelerator units required. For AcceleratorType=gpu, this is the device count (e.g., 1, 2, 4, 8 for tensor-parallel sizes). For AcceleratorType=cpu, this is the number of CPU cores (e.g., 128 for EPYC_ZEN5, 192 for EPYC_9965). Combined with cluster-level configuration to compute default resource requests in status.resources. For AcceleratorType=gpu, the per-unit interpretation depends on AcceleratorPartitioningMode: under "unpartitioned" (default) one unit is one whole GPU; under "partitioned" or a specific scheme one unit is one partition slice (e.g. CPX-NPS4 = 1/8 of a GPU). Host CPU and memory defaults are scaled by the recognized compute partition density (SPX=1, DPX=2, QPX=4, CPX=8). Geometry-agnostic "partitioned" and unknown schemes require explicit host resources because a safe scale cannot be inferred. |  | Minimum: 0 <br />Optional: \{\} |
| `acceleratorPartitioningMode` _string_ | AcceleratorPartitioningMode declares the GPU partition state the profile requires. Free-form string with reserved values:<br />""              - omitted; CRD-defaulted to "unpartitioned".<br />"unpartitioned" - hardware-default partition state. Matches unpartitioned MI300X (canonical SPX-NPS1) AND non-partitionable hardware (Radeon, etc.) — any node whose detector stamped aim-accelerator.partitioning-scheme.default.<br />"partitioned"   - any actively partitioned mode. Excludes both unpartitioned partitionable hardware and non-partitionable hardware.<br />"<C>-<M>"       - specific compute+memory scheme, e.g. "CPX-NPS4". Matches only nodes carrying that exact scheme label; does not match non-partitionable hardware.<br />Other values (e.g. "CPX" alone, or typos) are accepted but fail-safe to zero matching nodes under this iteration's label schema — compute-only / memory-only matching is not supported here. AIM Engine does NOT validate against AMD's hardware compatibility matrix; invalid combinations simply report MatchingNodes == 0. Resolves to a single Exists or DoesNotExist node-affinity term on the aim-accelerator.partitioning-scheme.* labels published by the AcceleratorDetector, AND-ed with the acceleratorModel term. | unpartitioned | MaxLength: 63 <br />Pattern: `^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$` <br />Optional: \{\} |
| `resources` _[ResourceRequirements](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#resourcerequirements-v1-core)_ | Resources is an optional override for K8s resource requests/limits. When set, merged on top of the defaults that AIM Engine computes from AcceleratorType, AcceleratorCount, and cluster-level configuration. Generated values account for an explicit opposite-side value so partial overrides cannot produce a request above its limit. The resolved result is written to status.resources. |  | Optional: \{\} |
| `minHostMemory` _[Quantity](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#quantity-resource-api)_ | MinHostMemory is the minimum host RAM per replica, excluding /dev/shm, e.g. 256Gi. It raises the memory request and limit AIM Engine generates. Explicit memory in spec.resources or AIMService spec.resources wins. Image discovery populates it from the source profile's metadata.min_host_memory_gi. It is set when a model needs more host memory than its accelerator count suggests, for example because it offloads weights to host memory. The generated limit adds the /dev/shm size, because /dev/shm usage counts against the container memory limit. |  | Optional: \{\} |
| `image` _string_ | Image is the deployment container image. Required. For purpose-built profiles: the full AIM image. For custom weight profiles: the base image (e.g., aim-base:0.8.5). |  | MinLength: 1 |
| `baseImageRef` _string_ | BaseImageRef is the clean AIM runtime image to use when a derivation or service overlay replaces this deployable profile's modelSources. Image discovery populates it from AIM_BASE_IMAGE_REF. User-authored profiles should set it explicitly when they are intended to seed weight-replacing copies. The copy deploys this image from the RuntimeConfig's baseImageRegistry, or from the source image's registry and org when that is unset. Its tag is kept exactly, except that a -rcN, -prN-rcN, or -preview tag of the MAJOR.MINOR aim-base scheme becomes its MAJOR.MINOR rolling tag. Base profiles may omit this field because their Image already names the runtime. Deployable profiles may also omit it when they will never seed a weight-replacing copy. |  | MinLength: 1 <br />Optional: \{\} |
| `modelSources` _[AIMModelSource](#aimmodelsource) array_ | ModelSources specifies model artifact sources for this profile. Populated during discovery or set by user. |  | Optional: \{\} |
| `containerEnv` _[EnvVar](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#envvar-v1-core) array_ | ContainerEnv specifies container-level env vars for the AIM runtime process (K8s pod spec). |  | Optional: \{\} |
| `imagePullSecrets` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#localobjectreference-v1-core) array_ | ImagePullSecrets lists secrets for pulling container images. |  | Optional: \{\} |
| `serviceAccountName` _string_ | ServiceAccountName specifies the service account for workloads. |  | Optional: \{\} |
| `features` _string array_ | Features lists optional capabilities the profile's image honours, e.g. "adapters" for LoRA serving. A service declaring spec.adapters is rejected (ConfigValid=False) unless its resolved profile lists "adapters" here. |  | Optional: \{\} |


#### AIMClusterRuntimeConfig



AIMClusterRuntimeConfig is a cluster-scoped runtime configuration for AIM services, models, and templates.

Cluster-scoped runtime configs provide platform-wide defaults that apply to all namespaces, making them ideal for organization-level policies such as storage classes, discovery behavior, model creation scope, and routing configuration.

When both cluster and namespace runtime configs exist with the same name, the configs are merged, and the namespace-scoped AIMRuntimeConfig takes precedence for any field that is set in both.



_Appears in:_
- [AIMClusterRuntimeConfigList](#aimclusterruntimeconfiglist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterRuntimeConfig` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMClusterRuntimeConfigSpec](#aimclusterruntimeconfigspec)_ |  |  |  |
| `status` _[AIMRuntimeConfigStatus](#aimruntimeconfigstatus)_ |  |  |  |


#### AIMClusterRuntimeConfigList



AIMClusterRuntimeConfigList contains a list of AIMClusterRuntimeConfig.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMClusterRuntimeConfigList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMClusterRuntimeConfig](#aimclusterruntimeconfig) array_ |  |  |  |




#### AIMModel



AIMModel is the Schema for the v1alpha2 AIMModel API.

AIMModel mirrors AIMService: the canonical Spec/Status types live in v1alpha1 and the v1alpha2 wrapper is a thin re-export so JSON wire format is identical between versions and the None conversion strategy works without a webhook.

v1alpha2 onboarding accepts exactly one of spec.image for discovery, spec.profiles for external derivation, or spec.modelId for generated profiles. Legacy v1alpha1 onboarding fields and the deprecated flat spec.derivedFrom shape are forbidden on NEW v1alpha2 objects. Each "forbidden" rule uses optionalOldSelf so that objects originally created via v1alpha1 (which legally carry spec.custom, spec.modelSources, spec.customTemplates, spec.profileCopy) and the early-iteration v1alpha2 objects (carrying spec.derivedFrom) can still be updated through the v1alpha2 surface — the reconciler must be able to add finalizers and patch the spec of legacy-shaped objects without being blocked by the v1alpha2 schema. Adding a legacy/deprecated field to an object that did not previously have it is still rejected.



_Appears in:_
- [AIMModelList](#aimmodellist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMModel` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMModelSpec](#aimmodelspec)_ |  |  |  |
| `status` _[AIMModelStatus](#aimmodelstatus)_ |  |  |  |


#### AIMModelList



AIMModelList contains a list of AIMModel.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMModelList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMModel](#aimmodel) array_ |  |  |  |






#### AIMProfile



AIMProfile is the Schema for namespace-scoped AIM profiles. A profile is a self-contained runtime configuration that answers five questions without consulting any other resource: model architecture, accelerator, K8s resources, runtime config, and container image.

Deployable profiles have both aimId and modelSources populated; base profiles (custom-model derivation source material) have neither. Mixed (one of the two set) is rejected to keep status.deployable derivable from spec.



_Appears in:_
- [AIMProfileList](#aimprofilelist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMProfile` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMProfileSpec](#aimprofilespec)_ |  |  |  |
| `status` _[AIMProfileStatus](#aimprofilestatus)_ |  |  |  |




#### AIMProfileCache



AIMProfileCache pre-warms model artifacts for a specified profile's model sources.



_Appears in:_
- [AIMProfileCacheList](#aimprofilecachelist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMProfileCache` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMProfileCacheSpec](#aimprofilecachespec)_ |  |  |  |
| `status` _[AIMProfileCacheStatus](#aimprofilecachestatus)_ |  |  |  |


#### AIMProfileCacheList



AIMProfileCacheList contains a list of AIMProfileCache.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMProfileCacheList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMProfileCache](#aimprofilecache) array_ |  |  |  |


#### AIMProfileCacheMode

_Underlying type:_ _string_

AIMProfileCacheMode controls the ownership behavior of artifacts created by a profile cache.

_Validation:_
- Enum: [Dedicated Shared]

_Appears in:_
- [AIMProfileCacheSpec](#aimprofilecachespec)

| Field | Description |
| --- | --- |
| `Dedicated` | ProfileCacheModeDedicated means artifacts are owned by this profile cache and garbage collected when it is deleted. |
| `Shared` | ProfileCacheModeShared means artifacts have no owner references and persist independently of the profile cache lifecycle. This is the default mode. |


#### AIMProfileCacheSpec



AIMProfileCacheSpec defines the desired state of AIMProfileCache.



_Appears in:_
- [AIMProfileCache](#aimprofilecache)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `profileName` _string_ | ProfileName is the name of the AIMProfile or AIMClusterProfile to cache. The controller resolves model sources from the referenced profile's spec.modelSources. |  | MinLength: 1 |
| `profileScope` _[AIMResolutionScope](#aimresolutionscope)_ | ProfileScope indicates whether the profile is namespace-scoped or cluster-scoped. |  | Enum: [Namespace Cluster] <br />Required: \{\} |
| `storageClassName` _string_ | StorageClassName specifies the storage class for cache volumes. When not specified, uses the cluster default storage class. |  | Optional: \{\} |
| `env` _[EnvVar](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#envvar-v1-core) array_ | Env specifies environment variables for authentication when downloading models. These variables are used for authentication with model registries (e.g., HuggingFace tokens). |  | Optional: \{\} |
| `runtimeConfigName` _string_ | Name is the name of the runtime config to use for this resource. If a runtime config with this name exists both as a namespace and a cluster runtime config, the values are merged together, the namespace config taking priority over the cluster config when there are conflicts. If this field is empty or set to `default`, the namespace / cluster runtime config with the name `default` is used, if it exists. |  | Optional: \{\} |
| `mode` _[AIMProfileCacheMode](#aimprofilecachemode)_ | Mode controls the ownership behavior of artifacts created by this profile cache.<br />- Dedicated: artifacts are owned by this profile cache and garbage collected when it's deleted.<br />- Shared (default): artifacts have no owner references and persist independently. | Shared | Enum: [Dedicated Shared] <br />Optional: \{\} |
| `requiresAdapterDisk` _boolean_ | RequiresAdapterDisk is DEPRECATED and has no effect. It is kept so that existing caches and manifests that set it remain valid, and will be removed in a future API version. An adapter-enabled AIMService adds the adapter disk to its base model AIMArtifact instead. |  | Optional: \{\} |


#### AIMProfileCacheStatus



AIMProfileCacheStatus defines the observed state of AIMProfileCache.



_Appears in:_
- [AIMProfileCache](#aimprofilecache)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the most recent generation observed by the controller. |  |  |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#condition-v1-meta) array_ | Conditions represent the latest observations of the profile cache state. |  |  |
| `status` _[AIMStatus](#aimstatus)_ | Status represents the current high-level status of the profile cache. | Pending | Enum: [Pending Progressing Ready Failed Degraded NotAvailable] |
| `artifacts` _object (keys:string, values:AIMResolvedArtifact)_ | Artifacts maps artifact names to their resolved AIMArtifact resources. |  | Optional: \{\} |


#### AIMProfileCachingConfig



AIMProfileCachingConfig configures model caching behavior for namespace-scoped profiles.



_Appears in:_
- [AIMProfileSpec](#aimprofilespec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `enabled` _boolean_ | Enabled controls whether caching is enabled for this profile. | false |  |
| `env` _[EnvVar](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#envvar-v1-core) array_ | Env specifies environment variables for the model download Jobs of this profile's caches, not for the inference container. The AIMService spec.caching.env and the model source env win over it, and it wins over the runtime config spec.caching.env. |  | Optional: \{\} |


#### AIMProfileList



AIMProfileList contains a list of AIMProfile.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMProfileList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMProfile](#aimprofile) array_ |  |  |  |


#### AIMProfileMatchingNodes



AIMProfileMatchingNodes counts the nodes matching a GPU profile by how they present their GPUs.



_Appears in:_
- [AIMProfileStatus](#aimprofilestatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `devicePlugin` _integer_ | DevicePlugin is the number of matching nodes that advertise their GPUs as device-plugin resources, such as amd.com/gpu. |  |  |
| `dra` _integer_ | DRA is the number of matching nodes whose GPUs are published by the AMD GPU DRA driver in gpu.amd.com ResourceSlices. |  |  |


#### AIMProfileSet



AIMProfileSet is the Schema for namespace-scoped profile derivation resources.



_Appears in:_
- [AIMProfileSetList](#aimprofilesetlist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMProfileSet` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMProfileSetSpec](#aimprofilesetspec)_ |  |  |  |
| `status` _[AIMProfileSetStatus](#aimprofilesetstatus)_ |  |  |  |


#### AIMProfileSetList



AIMProfileSetList contains a list of AIMProfileSet.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMProfileSetList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMProfileSet](#aimprofileset) array_ |  |  |  |






#### AIMProfileSpec



AIMProfileSpec defines the desired state of a namespace-scoped AIMProfile.



_Appears in:_
- [AIMProfile](#aimprofile)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `aimId` _string_ | AimId is the model architecture identifier (e.g., "qwen/qwen3-32b"). Primary matching axis for profile selection and custom weight onboarding. AimId is required for deployable profiles. Iteration 1 producers always emit deployable profiles, so AimId is effectively required there. Empty AimId is reserved for base profiles emitted by base-image discovery (custom-model derivation source material), which are not deployable until derived. Once set, AimId is immutable. |  | Optional: \{\} |
| `modelId` _string_ | ModelId is the specific model / HuggingFace URI (e.g., "qwen/qwen3-32b-fp8"). Determines the cache path (/workspace/cache/\{modelId\}) and serves as a secondary discriminator for custom weight matching. |  | Optional: \{\} |
| `profileId` _string_ | ProfileId is the on-disk profile identifier from the AIM image (e.g., "vllm-mi300x-fp8-tp1-latency"). Populated during discovery to link this CRD back to the profile YAML inside the container. Runtime projection retains this identifier as the mounted YAML filename. Not required for manually created profiles, which receive an engine-aware generated filename when omitted. |  | Optional: \{\} |
| `engine` _string_ | Engine identifies the inference engine (e.g., "vllm", "vllm_omni"). |  | Optional: \{\} |
| `variant` _string_ | Variant distinguishes profiles that share the same engine, accelerator, precision, count, and metric but use a different runtime recipe (for example, "usp4"). Discovered profiles preserve metadata.variant here so the projected profile YAML and filename retain the image's identity. |  | Pattern: `^[a-z][a-z0-9-]*$` <br />Optional: \{\} |
| `metric` _[AIMMetric](#aimmetric)_ | Metric is the optimization target for this profile. |  | Enum: [latency throughput] <br />Optional: \{\} |
| `precision` _[AIMPrecision](#aimprecision)_ | Precision is the numeric precision used by this profile. |  | Enum: [fp4 fp8 fp16 fp32 fp64 bf16 int4 int8] <br />Optional: \{\} |
| `type` _[AIMProfileType](#aimprofiletype)_ | Type indicates the optimization level. Hierarchy: optimized > general > preview > unoptimized. |  | Enum: [optimized general preview unoptimized] <br />Optional: \{\} |
| `autoSelectionPolicy` _[AIMProfileAutoSelectionPolicy](#aimprofileautoselectionpolicy)_ | AutoSelectionPolicy controls which optimization tiers may participate in automatic selection when the AIMService does not explicitly set minimumType. "optimized" applies the implicit optimized floor. "any" permits the profile to participate in a second selection pass regardless of its type, but only when no optimized candidate matched. It never overrides an explicitly authored minimumType. Explicit spec.profile.name resolution is unaffected. | optimized | Optional: \{\} |
| `primary` _boolean_ | Primary marks this as a default/recommended profile. When true, the profile is advertised for standard deployment and copied automatically for custom weight models. Defaults to false when not specified. | false |  |
| `manualSelectionOnly` _boolean_ | ManualSelectionOnly is DEPRECATED and no longer honored by the resolver. It was a binary gate excluding a profile from automatic AIMService selection. Optimization-tier consent is now expressed through the graded `type` hierarchy combined with the selector's `minimumType` floor, while eligibility for implicit any-tier automatic selection is expressed through `autoSelectionPolicy`. The field is retained for backward compatibility (existing objects and aim-build profile YAMLs still set it) but has no effect on selection; it will be removed in a future API version. Deprecated: superseded by `type`, selector `minimumType`, and `autoSelectionPolicy`; ignored by the resolver. | false |  |
| `engineArgs` _[JSON](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#json-v1-apiextensions-k8s-io)_ | EngineArgs contains inference engine CLI arguments as a free-form JSON object. Passed to the inference engine (e.g., vLLM) at startup. |  | Schemaless: \{\} <br />Optional: \{\} |
| `engineEnv` _object (keys:string, values:string)_ | EngineEnv contains environment variables for the inference engine subprocess. Applied via os.execv, distinct from container-level ContainerEnv. |  | Optional: \{\} |
| `acceleratorVendor` _[AcceleratorVendor](#acceleratorvendor)_ | AcceleratorVendor selects the vendor-specific device-plugin resource and vendor node label used for this profile. A generic NVIDIA profile can set this to "nvidia" without declaring an acceleratorModel; AIM Engine then requests nvidia.com/gpu and matches NVIDIA GPU nodes of any model. Empty preserves the legacy AMD behavior for profiles created before this field existed. |  | Optional: \{\} |
| `acceleratorModel` _string_ | AcceleratorModel is the accelerator identifier for node selection. Maps to a node label key using the Exists operator:<br />feature.node.kubernetes.io/aim-accelerator.\{value\}: Exists<br />Supports both specific models (e.g., "MI300X") and architecture-level fallbacks (e.g., "EPYC_ZEN5") — the AcceleratorDetector labels nodes with all applicable identifiers. |  | MaxLength: 63 <br />Pattern: `^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$` <br />Optional: \{\} |
| `acceleratorType` _[AcceleratorType](#acceleratortype)_ | AcceleratorType determines the resource derivation strategy: gpu or cpu. AIM Engine computes default resource requests from this field combined with AcceleratorCount and cluster-level configuration. |  | Enum: [gpu cpu] <br />Optional: \{\} |
| `acceleratorCount` _integer_ | AcceleratorCount is the number of accelerator units required. For AcceleratorType=gpu, this is the device count (e.g., 1, 2, 4, 8 for tensor-parallel sizes). For AcceleratorType=cpu, this is the number of CPU cores (e.g., 128 for EPYC_ZEN5, 192 for EPYC_9965). Combined with cluster-level configuration to compute default resource requests in status.resources. For AcceleratorType=gpu, the per-unit interpretation depends on AcceleratorPartitioningMode: under "unpartitioned" (default) one unit is one whole GPU; under "partitioned" or a specific scheme one unit is one partition slice (e.g. CPX-NPS4 = 1/8 of a GPU). Host CPU and memory defaults are scaled by the recognized compute partition density (SPX=1, DPX=2, QPX=4, CPX=8). Geometry-agnostic "partitioned" and unknown schemes require explicit host resources because a safe scale cannot be inferred. |  | Minimum: 0 <br />Optional: \{\} |
| `acceleratorPartitioningMode` _string_ | AcceleratorPartitioningMode declares the GPU partition state the profile requires. Free-form string with reserved values:<br />""              - omitted; CRD-defaulted to "unpartitioned".<br />"unpartitioned" - hardware-default partition state. Matches unpartitioned MI300X (canonical SPX-NPS1) AND non-partitionable hardware (Radeon, etc.) — any node whose detector stamped aim-accelerator.partitioning-scheme.default.<br />"partitioned"   - any actively partitioned mode. Excludes both unpartitioned partitionable hardware and non-partitionable hardware.<br />"<C>-<M>"       - specific compute+memory scheme, e.g. "CPX-NPS4". Matches only nodes carrying that exact scheme label; does not match non-partitionable hardware.<br />Other values (e.g. "CPX" alone, or typos) are accepted but fail-safe to zero matching nodes under this iteration's label schema — compute-only / memory-only matching is not supported here. AIM Engine does NOT validate against AMD's hardware compatibility matrix; invalid combinations simply report MatchingNodes == 0. Resolves to a single Exists or DoesNotExist node-affinity term on the aim-accelerator.partitioning-scheme.* labels published by the AcceleratorDetector, AND-ed with the acceleratorModel term. | unpartitioned | MaxLength: 63 <br />Pattern: `^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$` <br />Optional: \{\} |
| `resources` _[ResourceRequirements](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#resourcerequirements-v1-core)_ | Resources is an optional override for K8s resource requests/limits. When set, merged on top of the defaults that AIM Engine computes from AcceleratorType, AcceleratorCount, and cluster-level configuration. Generated values account for an explicit opposite-side value so partial overrides cannot produce a request above its limit. The resolved result is written to status.resources. |  | Optional: \{\} |
| `minHostMemory` _[Quantity](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#quantity-resource-api)_ | MinHostMemory is the minimum host RAM per replica, excluding /dev/shm, e.g. 256Gi. It raises the memory request and limit AIM Engine generates. Explicit memory in spec.resources or AIMService spec.resources wins. Image discovery populates it from the source profile's metadata.min_host_memory_gi. It is set when a model needs more host memory than its accelerator count suggests, for example because it offloads weights to host memory. The generated limit adds the /dev/shm size, because /dev/shm usage counts against the container memory limit. |  | Optional: \{\} |
| `image` _string_ | Image is the deployment container image. Required. For purpose-built profiles: the full AIM image. For custom weight profiles: the base image (e.g., aim-base:0.8.5). |  | MinLength: 1 |
| `baseImageRef` _string_ | BaseImageRef is the clean AIM runtime image to use when a derivation or service overlay replaces this deployable profile's modelSources. Image discovery populates it from AIM_BASE_IMAGE_REF. User-authored profiles should set it explicitly when they are intended to seed weight-replacing copies. The copy deploys this image from the RuntimeConfig's baseImageRegistry, or from the source image's registry and org when that is unset. Its tag is kept exactly, except that a -rcN, -prN-rcN, or -preview tag of the MAJOR.MINOR aim-base scheme becomes its MAJOR.MINOR rolling tag. Base profiles may omit this field because their Image already names the runtime. Deployable profiles may also omit it when they will never seed a weight-replacing copy. |  | MinLength: 1 <br />Optional: \{\} |
| `modelSources` _[AIMModelSource](#aimmodelsource) array_ | ModelSources specifies model artifact sources for this profile. Populated during discovery or set by user. |  | Optional: \{\} |
| `containerEnv` _[EnvVar](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#envvar-v1-core) array_ | ContainerEnv specifies container-level env vars for the AIM runtime process (K8s pod spec). |  | Optional: \{\} |
| `imagePullSecrets` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#localobjectreference-v1-core) array_ | ImagePullSecrets lists secrets for pulling container images. |  | Optional: \{\} |
| `serviceAccountName` _string_ | ServiceAccountName specifies the service account for workloads. |  | Optional: \{\} |
| `features` _string array_ | Features lists optional capabilities the profile's image honours, e.g. "adapters" for LoRA serving. A service declaring spec.adapters is rejected (ConfigValid=False) unless its resolved profile lists "adapters" here. |  | Optional: \{\} |
| `caching` _[AIMProfileCachingConfig](#aimprofilecachingconfig)_ | Caching configures model caching behavior for this namespace-scoped profile. |  | Optional: \{\} |


#### AIMProfileSpecCommon



AIMProfileSpecCommon contains spec fields shared between AIMProfile and AIMClusterProfile. A profile answers five questions without consulting any other resource: model architecture (aimId), accelerator (acceleratorVendor/Model/Type/Count), K8s resources (status.resources), runtime config (engineArgs, engineEnv), and container image (image).



_Appears in:_
- [AIMClusterProfileSpec](#aimclusterprofilespec)
- [AIMProfileSpec](#aimprofilespec)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `aimId` _string_ | AimId is the model architecture identifier (e.g., "qwen/qwen3-32b"). Primary matching axis for profile selection and custom weight onboarding. AimId is required for deployable profiles. Iteration 1 producers always emit deployable profiles, so AimId is effectively required there. Empty AimId is reserved for base profiles emitted by base-image discovery (custom-model derivation source material), which are not deployable until derived. Once set, AimId is immutable. |  | Optional: \{\} |
| `modelId` _string_ | ModelId is the specific model / HuggingFace URI (e.g., "qwen/qwen3-32b-fp8"). Determines the cache path (/workspace/cache/\{modelId\}) and serves as a secondary discriminator for custom weight matching. |  | Optional: \{\} |
| `profileId` _string_ | ProfileId is the on-disk profile identifier from the AIM image (e.g., "vllm-mi300x-fp8-tp1-latency"). Populated during discovery to link this CRD back to the profile YAML inside the container. Runtime projection retains this identifier as the mounted YAML filename. Not required for manually created profiles, which receive an engine-aware generated filename when omitted. |  | Optional: \{\} |
| `engine` _string_ | Engine identifies the inference engine (e.g., "vllm", "vllm_omni"). |  | Optional: \{\} |
| `variant` _string_ | Variant distinguishes profiles that share the same engine, accelerator, precision, count, and metric but use a different runtime recipe (for example, "usp4"). Discovered profiles preserve metadata.variant here so the projected profile YAML and filename retain the image's identity. |  | Pattern: `^[a-z][a-z0-9-]*$` <br />Optional: \{\} |
| `metric` _[AIMMetric](#aimmetric)_ | Metric is the optimization target for this profile. |  | Enum: [latency throughput] <br />Optional: \{\} |
| `precision` _[AIMPrecision](#aimprecision)_ | Precision is the numeric precision used by this profile. |  | Enum: [fp4 fp8 fp16 fp32 fp64 bf16 int4 int8] <br />Optional: \{\} |
| `type` _[AIMProfileType](#aimprofiletype)_ | Type indicates the optimization level. Hierarchy: optimized > general > preview > unoptimized. |  | Enum: [optimized general preview unoptimized] <br />Optional: \{\} |
| `autoSelectionPolicy` _[AIMProfileAutoSelectionPolicy](#aimprofileautoselectionpolicy)_ | AutoSelectionPolicy controls which optimization tiers may participate in automatic selection when the AIMService does not explicitly set minimumType. "optimized" applies the implicit optimized floor. "any" permits the profile to participate in a second selection pass regardless of its type, but only when no optimized candidate matched. It never overrides an explicitly authored minimumType. Explicit spec.profile.name resolution is unaffected. | optimized | Optional: \{\} |
| `primary` _boolean_ | Primary marks this as a default/recommended profile. When true, the profile is advertised for standard deployment and copied automatically for custom weight models. Defaults to false when not specified. | false |  |
| `manualSelectionOnly` _boolean_ | ManualSelectionOnly is DEPRECATED and no longer honored by the resolver. It was a binary gate excluding a profile from automatic AIMService selection. Optimization-tier consent is now expressed through the graded `type` hierarchy combined with the selector's `minimumType` floor, while eligibility for implicit any-tier automatic selection is expressed through `autoSelectionPolicy`. The field is retained for backward compatibility (existing objects and aim-build profile YAMLs still set it) but has no effect on selection; it will be removed in a future API version. Deprecated: superseded by `type`, selector `minimumType`, and `autoSelectionPolicy`; ignored by the resolver. | false |  |
| `engineArgs` _[JSON](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#json-v1-apiextensions-k8s-io)_ | EngineArgs contains inference engine CLI arguments as a free-form JSON object. Passed to the inference engine (e.g., vLLM) at startup. |  | Schemaless: \{\} <br />Optional: \{\} |
| `engineEnv` _object (keys:string, values:string)_ | EngineEnv contains environment variables for the inference engine subprocess. Applied via os.execv, distinct from container-level ContainerEnv. |  | Optional: \{\} |
| `acceleratorVendor` _[AcceleratorVendor](#acceleratorvendor)_ | AcceleratorVendor selects the vendor-specific device-plugin resource and vendor node label used for this profile. A generic NVIDIA profile can set this to "nvidia" without declaring an acceleratorModel; AIM Engine then requests nvidia.com/gpu and matches NVIDIA GPU nodes of any model. Empty preserves the legacy AMD behavior for profiles created before this field existed. |  | Optional: \{\} |
| `acceleratorModel` _string_ | AcceleratorModel is the accelerator identifier for node selection. Maps to a node label key using the Exists operator:<br />feature.node.kubernetes.io/aim-accelerator.\{value\}: Exists<br />Supports both specific models (e.g., "MI300X") and architecture-level fallbacks (e.g., "EPYC_ZEN5") — the AcceleratorDetector labels nodes with all applicable identifiers. |  | MaxLength: 63 <br />Pattern: `^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$` <br />Optional: \{\} |
| `acceleratorType` _[AcceleratorType](#acceleratortype)_ | AcceleratorType determines the resource derivation strategy: gpu or cpu. AIM Engine computes default resource requests from this field combined with AcceleratorCount and cluster-level configuration. |  | Enum: [gpu cpu] <br />Optional: \{\} |
| `acceleratorCount` _integer_ | AcceleratorCount is the number of accelerator units required. For AcceleratorType=gpu, this is the device count (e.g., 1, 2, 4, 8 for tensor-parallel sizes). For AcceleratorType=cpu, this is the number of CPU cores (e.g., 128 for EPYC_ZEN5, 192 for EPYC_9965). Combined with cluster-level configuration to compute default resource requests in status.resources. For AcceleratorType=gpu, the per-unit interpretation depends on AcceleratorPartitioningMode: under "unpartitioned" (default) one unit is one whole GPU; under "partitioned" or a specific scheme one unit is one partition slice (e.g. CPX-NPS4 = 1/8 of a GPU). Host CPU and memory defaults are scaled by the recognized compute partition density (SPX=1, DPX=2, QPX=4, CPX=8). Geometry-agnostic "partitioned" and unknown schemes require explicit host resources because a safe scale cannot be inferred. |  | Minimum: 0 <br />Optional: \{\} |
| `acceleratorPartitioningMode` _string_ | AcceleratorPartitioningMode declares the GPU partition state the profile requires. Free-form string with reserved values:<br />""              - omitted; CRD-defaulted to "unpartitioned".<br />"unpartitioned" - hardware-default partition state. Matches unpartitioned MI300X (canonical SPX-NPS1) AND non-partitionable hardware (Radeon, etc.) — any node whose detector stamped aim-accelerator.partitioning-scheme.default.<br />"partitioned"   - any actively partitioned mode. Excludes both unpartitioned partitionable hardware and non-partitionable hardware.<br />"<C>-<M>"       - specific compute+memory scheme, e.g. "CPX-NPS4". Matches only nodes carrying that exact scheme label; does not match non-partitionable hardware.<br />Other values (e.g. "CPX" alone, or typos) are accepted but fail-safe to zero matching nodes under this iteration's label schema — compute-only / memory-only matching is not supported here. AIM Engine does NOT validate against AMD's hardware compatibility matrix; invalid combinations simply report MatchingNodes == 0. Resolves to a single Exists or DoesNotExist node-affinity term on the aim-accelerator.partitioning-scheme.* labels published by the AcceleratorDetector, AND-ed with the acceleratorModel term. | unpartitioned | MaxLength: 63 <br />Pattern: `^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$` <br />Optional: \{\} |
| `resources` _[ResourceRequirements](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#resourcerequirements-v1-core)_ | Resources is an optional override for K8s resource requests/limits. When set, merged on top of the defaults that AIM Engine computes from AcceleratorType, AcceleratorCount, and cluster-level configuration. Generated values account for an explicit opposite-side value so partial overrides cannot produce a request above its limit. The resolved result is written to status.resources. |  | Optional: \{\} |
| `minHostMemory` _[Quantity](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#quantity-resource-api)_ | MinHostMemory is the minimum host RAM per replica, excluding /dev/shm, e.g. 256Gi. It raises the memory request and limit AIM Engine generates. Explicit memory in spec.resources or AIMService spec.resources wins. Image discovery populates it from the source profile's metadata.min_host_memory_gi. It is set when a model needs more host memory than its accelerator count suggests, for example because it offloads weights to host memory. The generated limit adds the /dev/shm size, because /dev/shm usage counts against the container memory limit. |  | Optional: \{\} |
| `image` _string_ | Image is the deployment container image. Required. For purpose-built profiles: the full AIM image. For custom weight profiles: the base image (e.g., aim-base:0.8.5). |  | MinLength: 1 |
| `baseImageRef` _string_ | BaseImageRef is the clean AIM runtime image to use when a derivation or service overlay replaces this deployable profile's modelSources. Image discovery populates it from AIM_BASE_IMAGE_REF. User-authored profiles should set it explicitly when they are intended to seed weight-replacing copies. The copy deploys this image from the RuntimeConfig's baseImageRegistry, or from the source image's registry and org when that is unset. Its tag is kept exactly, except that a -rcN, -prN-rcN, or -preview tag of the MAJOR.MINOR aim-base scheme becomes its MAJOR.MINOR rolling tag. Base profiles may omit this field because their Image already names the runtime. Deployable profiles may also omit it when they will never seed a weight-replacing copy. |  | MinLength: 1 <br />Optional: \{\} |
| `modelSources` _[AIMModelSource](#aimmodelsource) array_ | ModelSources specifies model artifact sources for this profile. Populated during discovery or set by user. |  | Optional: \{\} |
| `containerEnv` _[EnvVar](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#envvar-v1-core) array_ | ContainerEnv specifies container-level env vars for the AIM runtime process (K8s pod spec). |  | Optional: \{\} |
| `imagePullSecrets` _[LocalObjectReference](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#localobjectreference-v1-core) array_ | ImagePullSecrets lists secrets for pulling container images. |  | Optional: \{\} |
| `serviceAccountName` _string_ | ServiceAccountName specifies the service account for workloads. |  | Optional: \{\} |
| `features` _string array_ | Features lists optional capabilities the profile's image honours, e.g. "adapters" for LoRA serving. A service declaring spec.adapters is rejected (ConfigValid=False) unless its resolved profile lists "adapters" here. |  | Optional: \{\} |


#### AIMProfileStatus



AIMProfileStatus defines the observed state of AIMProfile / AIMClusterProfile.



_Appears in:_
- [AIMClusterProfile](#aimclusterprofile)
- [AIMProfile](#aimprofile)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `observedGeneration` _integer_ | ObservedGeneration is the most recent generation observed by the controller. |  |  |
| `status` _[AIMStatus](#aimstatus)_ | Status represents the current high-level status of this profile. Ready: at least one cluster node matches the profile's accelerator labels and resource requests. NotAvailable: no matching nodes found. | Pending | Enum: [Pending Progressing Ready Degraded Failed NotAvailable] |
| `deployable` _boolean_ | Deployable reports whether the profile is materialised enough to back an AIMService: true when spec.aimId and spec.modelSources are both populated, false for base profiles awaiting derivation. Image discovery of a deployable AIM image emits deployable profiles; base-image discovery emits base profiles (no aimId/modelSources) that a custom-model AIMModel derives into deployable copies. | false |  |
| `sourceModel` _[ProfileSourceModel](#profilesourcemodel)_ | SourceModel identifies the producing AIM(Cluster)Model for profiles owned by AIMModel reconcilers. Empty for user-authored profiles. |  | Optional: \{\} |
| `origin` _[ProfileOrigin](#profileorigin)_ | Origin classifies how this profile was produced:<br />- discovered: emitted by image discovery (AIMModel.spec.image).<br />- derived: emitted by an AIMProfileSet or AIMModel.spec.profiles.derivedFrom.<br />- generated: emitted from AIMModel.spec.modelId and a RuntimeConfig fallback.<br />- user-authored: created independently by a user.<br />Backfilled by the AIMProfile reconciler when not stamped at creation time; user-authored profiles default to `user-authored`. |  | Enum: [discovered derived generated user-authored] <br />Optional: \{\} |
| `version` _string_ | Version is extracted from the spec.image tag during reconciliation (e.g., "0.8.5"). |  | Optional: \{\} |
| `baseImage` _string_ | BaseImage is the canonical runtime lineage: spec.baseImageRef when set, otherwise the AIM_BASE_IMAGE_REF that AIMModel discovery extracted from the source image, as recorded. Derivations that replace model sources deploy it as described on spec.baseImageRef. Empty when neither is known; weight-replacing derivations from deployable profiles then defer rather than guessing a runtime image. |  | Optional: \{\} |
| `matchingNodes` _integer_ | MatchingNodes is the count of cluster nodes that can serve the profile: nodes matching the accelerator labels and status.resources requests, and nodes whose AMD GPU DRA devices match the profile. Zero means NotAvailable. See matchingNodesByAllocation for the split. |  | Optional: \{\} |
| `matchingNodesByAllocation` _[AIMProfileMatchingNodes](#aimprofilematchingnodes)_ | MatchingNodesByAllocation counts the nodes matching a GPU profile by how they present their GPUs: as device-plugin resources, or through the AMD GPU DRA driver. Unset for profiles without a GPU requirement. |  | Optional: \{\} |
| `hardwareSummary` _string_ | HardwareSummary is a human-readable string describing the hardware requirements. Format: "\{count\} x \{model\}" for GPU (e.g., "1 x MI300X") or "CPU" for CPU-only. |  | Optional: \{\} |
| `resources` _[ResourceRequirements](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#resourcerequirements-v1-core)_ | Resources contains the definitive K8s resource requests/limits used for deployment. Computed by AIM Engine from AcceleratorType, AcceleratorCount, and cluster-level configuration, then merged with any spec.resources override. |  | Optional: \{\} |
| `resolvedNodeAffinity` _[NodeAffinity](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#nodeaffinity-v1-core)_ | ResolvedNodeAffinity contains the computed node affinity rules derived from spec.acceleratorModel. Used by AIMService when building InferenceService pods. |  | Optional: \{\} |
| `projectedRuntimeName` _string_ | ProjectedRuntimeName is the name of the per-profile KServe ServingRuntime / ClusterServingRuntime this profile projects (aim-<truncated-profile>-<hash>). Because that object name is truncated and hashed for length-safety and collision-freedom, it is not reversible; this field is the authoritative profile→runtime lookup for humans and tooling. Set alongside RuntimeProjected=True. It follows the projection's additive/degrade lifecycle: it is kept in place when the projection gate later flips but the runtime is retained (RuntimeProjected=Degraded), and is empty when no per-profile runtime is projected (e.g. Reduced mode, or a profile that was never projectable). |  | Optional: \{\} |
| `projectedModelSlugRuntimeName` _string_ | ProjectedModelSlugRuntimeName is the name of the readable model-slug primary runtime (aim-<model-slug>) this profile publishes when it is its model's primary under Reduced or Both projection mode. Empty otherwise (Exhaustive mode, or a non-primary / non-projectable profile). Like ProjectedRuntimeName it follows the additive/degrade lifecycle and is not cleared when the gate flips while the runtime survives. |  | Optional: \{\} |
| `conditions` _[Condition](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#condition-v1-meta) array_ | Conditions represent the latest observations of profile state. |  |  |




#### AIMRuntimeConfig



AIMRuntimeConfig is the Schema for namespace-scoped AIM runtime configurations.



_Appears in:_
- [AIMRuntimeConfigList](#aimruntimeconfiglist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMRuntimeConfig` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMRuntimeConfigSpec](#aimruntimeconfigspec)_ |  |  |  |
| `status` _[AIMRuntimeConfigStatus](#aimruntimeconfigstatus)_ |  |  |  |


#### AIMRuntimeConfigList



AIMRuntimeConfigList contains a list of AIMRuntimeConfig.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMRuntimeConfigList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMRuntimeConfig](#aimruntimeconfig) array_ |  |  |  |


#### AIMService



AIMService manages a KServe-based AIM inference service for the selected model and template. Note: KServe uses {name}-{namespace} format which must not exceed 63 characters. This constraint is validated at runtime since CEL cannot access metadata.namespace.



_Appears in:_
- [AIMServiceList](#aimservicelist)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMService` | | |
| `metadata` _[ObjectMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#objectmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `spec` _[AIMServiceSpec](#aimservicespec)_ |  |  |  |
| `status` _[AIMServiceStatus](#aimservicestatus)_ |  |  |  |


#### AIMServiceList



AIMServiceList contains a list of AIMService.





| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `apiVersion` _string_ | `aim.eai.amd.com/v1alpha2` | | |
| `kind` _string_ | `AIMServiceList` | | |
| `metadata` _[ListMeta](https://kubernetes.io/docs/reference/generated/kubernetes-api/v1.32/#listmeta-v1-meta)_ | Refer to Kubernetes API documentation for fields of `metadata`. |  |  |
| `items` _[AIMService](#aimservice) array_ |  |  |  |




















#### ProfileSourceModel



ProfileSourceModel identifies the producing AIM(Cluster)Model for a reconciler-produced profile. Stamped from owner references during reconciliation; left unset for user-authored profiles.



_Appears in:_
- [AIMProfileStatus](#aimprofilestatus)

| Field | Description | Default | Validation |
| --- | --- | --- | --- |
| `name` _string_ | Name is the producing model's name. |  |  |
| `kind` _[ProfileSourceModelKind](#profilesourcemodelkind)_ | Kind is the producing model's kind ("AIMModel" or "AIMClusterModel"). |  | Enum: [AIMModel AIMClusterModel] |
| `namespace` _string_ | Namespace is the producing model's namespace. Empty when Kind is AIMClusterModel (cluster-scoped). |  | Optional: \{\} |


#### ProfileSourceModelKind

_Underlying type:_ _string_

ProfileSourceModelKind identifies whether a profile's source model is namespace-scoped (AIMModel) or cluster-scoped (AIMClusterModel).

_Validation:_
- Enum: [AIMModel AIMClusterModel]

_Appears in:_
- [ProfileSourceModel](#profilesourcemodel)

| Field | Description |
| --- | --- |
| `AIMModel` |  |
| `AIMClusterModel` |  |
