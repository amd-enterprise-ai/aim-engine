# Upgrading

This guide covers upgrading AIM Engine to a new version. If the cluster still
has template objects or AIMServices on the template pipeline, follow
[Migration window](#migration-window) on v0.2.7 or a later 0.2.x release
before you upgrade. Upgrade older releases to the latest 0.2.x release first.

## Upgrade Procedure

### 1. Inventory derived runtime image lineage

Current releases deploy the `AIM_BASE_IMAGE_REF` recorded by an image producer
with its tag kept exactly, instead of truncating it to `MAJOR.MINOR`; only
`-rcN`, `-prN-rcN`, and `-preview` tags of the `MAJOR.MINOR` aim-base scheme
still resolve to their `MAJOR.MINOR` rolling tag. The
registry and org come from `baseImageRegistry`, or from the source model image
when that is unset. Images that don't record `AIM_BASE_IMAGE_REF` (official
images before `0.9.0`) can no longer seed weight-replacing derivations without
an explicit `overrides.image`. Before upgrading, inventory deployable profiles
that can seed weight-replacing derivations but do not yet expose runtime
lineage:

```bash
kubectl get aimprofile -A -o json | jq -r '
  .items[]
  | select((.spec.aimId // "") != "")
  | select(((.spec.modelSources // []) | length) > 0)
  | select((.spec.baseImageRef // "") == "")
  | select((.metadata.annotations["aim.eai.amd.com/base-image"] // "") == "")
  | select((.status.baseImage // "") == "")
  | [.metadata.namespace, .metadata.name, .spec.image] | @tsv'

kubectl get aimclusterprofile -o json | jq -r '
  .items[]
  | select((.spec.aimId // "") != "")
  | select(((.spec.modelSources // []) | length) > 0)
  | select((.spec.baseImageRef // "") == "")
  | select((.metadata.annotations["aim.eai.amd.com/base-image"] // "") == "")
  | select((.status.baseImage // "") == "")
  | [.metadata.name, .spec.image] | @tsv'
```

These profiles continue to serve normally. They need `spec.baseImageRef` only
if a ProfileSet or `AIMService.spec.profileOverrides.modelSources` will replace
their weights.

Also inventory models whose cached metadata predates base-image extraction:

```bash
kubectl get aimmodel -A -o json | jq -r '
  .items[]
  | select(.status.imageMetadata != null)
  | select((.status.imageMetadata.baseImageRef // "") == "")
  | [.metadata.namespace, .metadata.name, .spec.image] | @tsv'

kubectl get aimclustermodel -o json | jq -r '
  .items[]
  | select(.status.imageMetadata != null)
  | select((.status.imageMetadata.baseImageRef // "") == "")
  | [.metadata.name, .spec.image] | @tsv'
```

The upgraded controller re-inspects these cached images. If reinspection fails,
the cached metadata remains usable: normal model serving does not become
unready, and the non-gating `RuntimeImageLineage=False` condition
reports `BaseImageRefInspectionFailed`. Fix registry connectivity or the
model's `imagePullSecrets`; a later reconcile can retry the migration.
If changing only Secret data does not enqueue the model in your installation,
update any harmless annotation on the affected `AIMModel` or
`AIMClusterModel` after fixing access to trigger that reconcile.

When registry access cannot be restored, copy the complete object from
`status.imageMetadata` into `spec.imageMetadata` and add the producer's exact
`baseImageRef`:

```yaml
spec:
  imageMetadata:
    # Preserve model, oci, originalLabels, and any other existing metadata.
    # This spec object becomes authoritative and disables remote extraction.
    baseImageRef: docker.io/amdenterpriseai/aim-base:0.11
```

Do not set only `baseImageRef` when the status object contains other metadata:
`spec.imageMetadata` replaces extracted metadata as a whole rather than merging
field by field. Obtain the exact reference from the image producer; do not
derive it by truncating the model image's tag or substituting its registry.

If inspection succeeds but the image genuinely lacks `AIM_BASE_IMAGE_REF`, the
condition reports `BaseImageRefMissing` and the controller records the current
metadata contract so it does not repeatedly inspect that image. In either case,
only new weight-replacing profile copies that need the unresolved runtime
lineage are deferred.

### 2. Update CRDs first

CRDs must be updated before the operator, as new operator versions may depend on new CRD fields.
Download the preflight as in [Run the upgrade preflight](#run-the-upgrade-preflight), and upgrade
the CRDs only when it passes:

```bash
bash upgrade-preflight.sh &&
  helm upgrade aim-engine-crds oci://docker.io/amdenterpriseai/aim-engine-crds-chart \
    --version <new-version> \
    --namespace aim-system
```

This deletes the template CRDs. See
[Remove the template CRDs](#remove-the-template-crds) first.

Upgrade the operator right after the CRDs, with only steps 3 and 4 in between.
The running v0.2.7 pod survives the CRDs upgrade, but a restarted v0.2.7 pod
can't run on the new CRDs: it exits about every two minutes on
`Could not wait for Cache to sync`, and reports Ready in between.

Wait for the CRDs to become established:

```bash
kubectl wait --for=condition=Established \
  crd/aimprofiles.aim.eai.amd.com \
  crd/aimclusterprofiles.aim.eai.amd.com \
  crd/aimruntimeconfigs.aim.eai.amd.com \
  crd/aimclusterruntimeconfigs.aim.eai.amd.com
```

### 3. Configure lineage and the aim-base registry

After updating the CRDs but before upgrading the operator:

1. Set `spec.baseImageRef` on affected hand-authored deployable profiles.
2. Derived images keep taking aim-base's registry and org from the model image,
   so public installations and mirrors that host both the model images and
   aim-base need no RuntimeConfig change.
3. If aim-base lives in a different registry from the model images, set
   `baseImageRegistry` on `default` and on each named RuntimeConfig selected by
   services; named configurations do not inherit it from `default`.

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterRuntimeConfig
metadata:
  name: default
spec:
  baseImageRegistry: registry.example.com/amdenterpriseai
```

Derived images now use the exact tag that each model image records, so
confirm that tag exists in your registry. Pre-release tags of the
`MAJOR.MINOR` aim-base scheme, such as `2026.11.0-rc11`, `2026.15.0-pr1656-rc2`,
or `0.14-preview`, still resolve to their `MAJOR.MINOR` rolling tag. Tags that
name the engine, such as `aim-instinct-base:1.2.0-vllm0.6.3`, are kept exactly.

Existing derived profiles are updated in place when the upgraded controller
reconciles exact producer lineage. For example, a previously synthesized
`aim-base:0.13` can become `aim-base:0.13.1`, and a date tag such as
`aim-base:2026.11` can become `aim-base:2026.11.0`. Running fine-tuned services
that consume those profiles can therefore roll and pull a new image of about
9 GB; plan registry bandwidth and rollout capacity accordingly.

### 4. Move download settings to `spec.caching.env`

Download Jobs read the runtime config `spec.caching.env` and no longer read the runtime config `spec.env`. A download credential or setting that a runtime config sets in `spec.env`, such as `HF_TOKEN`, `HF_ENDPOINT`, `AIM_DOWNLOADER_PROTOCOL`, an S3 credential such as `AWS_ACCESS_KEY_ID`, or a proxy variable, no longer reaches downloads after the operator upgrade. Move it before then. See [Download Job env](../concepts/runtime-config.md#download-job-env).

After updating the CRDs but before upgrading the operator:

1. List the runtime configs and the names in their `spec.env`:

   ```bash
   kubectl get aimclusterruntimeconfig -o json | \
     jq -r '.items[] | select(.spec.env != null) | [.metadata.name, ([.spec.env[].name] | join(","))] | @tsv'
   kubectl get aimruntimeconfig -A -o json | \
     jq -r '.items[] | select(.spec.env != null) | [.metadata.namespace, .metadata.name, ([.spec.env[].name] | join(","))] | @tsv'
   ```

   The [upgrade preflight](#run-the-upgrade-preflight) names the download variables among them in `runtime-config-download-env` lines. Before the CRD update these are `INFO` lines. After it, each variable that `spec.caching.env` doesn't set yet is a `FAIL` line, and the preflight passes once you have copied them all.

2. Copy each download setting into the `spec.caching.env` of the same runtime config. The operator before the upgrade doesn't read `spec.caching.env`, so the copy doesn't change running downloads:

   ```yaml
   apiVersion: aim.eai.amd.com/v1alpha2
   kind: AIMRuntimeConfig
   metadata:
     name: default
     namespace: ml-team
   spec:
     caching:
       env:
         - name: HF_TOKEN
           valueFrom:
             secretKeyRef:
               name: hf-credentials
               key: token
   ```

3. Remove the entries that only downloads need from `spec.env`, just before or after the operator upgrade. If you remove them before, downloads that the old operator starts in between run without them. The new operator adds the runtime config `spec.env` to the inference containers of profile services (see [Env for profile services](#env-for-profile-services)), so if you remove them after, those pods restart again. Keep an entry in `spec.env` as well when inference containers need it, for example `HF_TOKEN` for a model without `modelSources` (see [Choosing where to set a variable](../reference/environment-variables.md#choosing-where-to-set-a-variable)).

With Helm, the chart renders `clusterRuntimeConfig.spec` as the spec of its `AIMClusterRuntimeConfig`, so download settings set through `clusterRuntimeConfig.spec.env` move to `clusterRuntimeConfig.spec.caching.env`:

```yaml
clusterRuntimeConfig:
  spec:
    caching:
      env:
        - name: AIM_DOWNLOADER_PROTOCOL
          value: "HTTP,XET"
```

Helm applies this with the operator upgrade. `--reuse-values` keeps the stored `clusterRuntimeConfig.spec.env` and doesn't add the new path, so set it explicitly, for example with `--reuse-values --values download-env.yaml`. Helm replaces a list as a whole: to remove the download entries from `clusterRuntimeConfig.spec.env`, set the full list that remains.

### 5. Upgrade the operator

```bash
helm upgrade aim-engine oci://docker.io/amdenterpriseai/aim-engine-chart \
  --version <new-version> \
  --namespace aim-system \
  --reuse-values
```

Or with updated values:

```bash
helm upgrade aim-engine oci://docker.io/amdenterpriseai/aim-engine-chart \
  --version <new-version> \
  --namespace aim-system \
  --values my-values.yaml
```

### Scale-from-zero Helm value migration

The gateway provider now selects both the controller metric contract and the
matching collector. Replace legacy values before upgrading:

- The new default is `scaleFromZero.gatewayProvider=none`. Set a provider
  explicitly before upgrading any installation with `minReplicas: 0`
  AIMServices.
- `scaleFromZero.gatewayActivationScope=httproute` becomes
  `scaleFromZero.gatewayProvider=envoyGateway`.
  Selecting this provider manages the collector only; install the
  Gateway-targeted `EnvoyExtensionPolicy` and configure the `EnvoyProxy`
  source-side delta OTLP sink independently for every Gateway used by
  AIMServices. Follow the
  [optional Envoy scale-from-zero guide](envoy-gateway-scale-from-zero.md).
- `scaleFromZero.gatewayActivationScope=deployment` becomes
  `scaleFromZero.gatewayProvider=kgateway`.
- `scaleFromZero.gatewayMetricsCollector.enable=true|false` becomes
  `scaleFromZero.gatewayMetricsCollector.management=helm|external`.
- `scaleFromZero.gatewayMetricsCollector.gatewayName` moves to
  `scaleFromZero.gatewayMetricsCollector.kgateway.gatewayName`.

Changing an existing installation from the kgateway provider to Envoy Gateway
also changes routing and metric identity. Follow
[Migrate from kgateway to Envoy Gateway](migrating-kgateway-to-envoy-gateway.md)
rather than treating it as only a Helm value rename.

The chart rejects legacy keys rather than silently selecting the wrong
collector. When a release has stored those keys, upgrade with a migrated values
file and `--reset-values` instead of `--reuse-values`.

Existing Envoy Gateway installations must coordinate the collector and
platform-owned `EnvoyProxy` change. To avoid losing a cold activation request
during the handoff:

1. Temporarily set affected AIMServices to `minReplicas >= 1`.
2. Upgrade or replace the collector so its OTLP receiver Service is Ready.
3. Add the `reportCountersAsDeltas: true` OTLP sink to each relevant
   `EnvoyProxy`.
4. Verify that normalized activation metrics reach keda-otel-add-on.
5. Restore the intended `minReplicas: 0` settings.

Helm removes its obsolete pod-discovery ClusterRole and binding automatically.
For the standalone collector, remove the legacy resources after applying the
new manifest:

```bash
kubectl delete clusterrole envoy-gateway-metrics-collector \
  --ignore-not-found
kubectl delete clusterrolebinding envoy-gateway-metrics-collector \
  --ignore-not-found
```

### KServe v0.20 and LLMInferenceService support

AIM Engine is tested against KServe v0.20.0. InferenceService serving still
works on KServe v0.16.1 and later, so upgrading KServe is optional unless you
want LLMInferenceService serving.

Existing AIMServices are unaffected. `spec.servingAPI` defaults to
`InferenceService`, and the first reconcile after the upgrade records it in
`status.servingAPI` without changing the workload.

The operator chart adds RBAC for `llminferenceservices` and
`llminferenceserviceconfigs` (`serving.kserve.io`) and
`opentelemetrycollectors` (`opentelemetry.io`), and two values,
`manager.enableLLMInferenceService` (default `true`) and
`manager.kserveNamespace` (default `kserve-system`). Upgrading with
`--reuse-values` is safe: when the stored values lack these keys, the operator
uses the same defaults.

To upgrade KServe, upgrade the `kserve-crd` chart first, then the controller.
KServe v0.17 renamed the controller chart from `kserve` to `kserve-resources`;
upgrade the existing release to the new chart and keep its name:

```bash
helm upgrade kserve-crd oci://ghcr.io/kserve/charts/kserve-crd \
  --namespace kserve-system --version v0.20.0

helm upgrade kserve oci://ghcr.io/kserve/charts/kserve-resources \
  --namespace kserve-system --version v0.20.0 \
  --values kserve-values.yaml
```

To serve AIMServices through an LLMInferenceService, install the KServe
LLMInferenceService controller and its CRDs as described in
[LLMInferenceService support](kserve-configuration.md#llminferenceservice-support).
To autoscale those services, also install the OpenTelemetry Operator. AIM
Engine detects these CRDs only at startup, so restart it after installing
them:

```bash
kubectl rollout restart deployment -n aim-system \
  -l control-plane=controller-manager,app.kubernetes.io/name=aim-engine
```

Once support is enabled, every projectable AIMProfile and AIMClusterProfile
also projects an `aim-*` LLMInferenceServiceConfig: next to its ServingRuntime
for namespace profiles, and in `manager.kserveNamespace` for cluster profiles.
These configs are owned by their profile and garbage-collected with it. Set
`manager.enableLLMInferenceService=false` to opt out.

A sample service is in `config/samples/aim_v1alpha2_aimservice_llminferenceservice.yaml`.

### From v0.2.8 or earlier: GPU services restart once

Every GPU profile's node affinity now excludes nodes with more than one GPU model (see [Nodes with mixed GPU models](../concepts/accelerator-detection.md#nodes-with-mixed-gpu-models)). A node with one unrecognised GPU next to known ones counts as mixed too. The affinity change rolls every GPU InferenceService once after the upgrade, so plan for spare GPU capacity: where no GPUs are free for the replacement pods, a rollout waits with the old pods still serving.

Pods already running on a mixed-model node keep running, but their replacement pods can't be scheduled there. If a model's only GPUs are on mixed-model nodes, its replacement pods stay Pending until an administrator changes the cluster, for example by adding single-model nodes, or by replacing the device plugin with the AMD GPU DRA driver on those nodes after moving their GPU pods off them. In the default `Auto` mode, a service moves to DRA once only DRA nodes have its GPUs and its device-plugin pods have stopped; with `acceleratorAllocation.mode: DevicePlugin` it stays Pending (see [GPU allocation through DRA](#gpu-allocation-through-dra)). They don't recover on their own.

Once the accelerator detector has relabelled the nodes after the upgrade, list the mixed-model nodes with:

```bash
kubectl get nodes -l feature.node.kubernetes.io/aim-accelerator.mixed-models.GPU
```

### GPU allocation through DRA

GPU allocation through DRA is experimental. Existing services keep requesting `amd.com/gpu` while a device-plugin node has their GPUs. With the default `acceleratorAllocation.mode: Auto`, a service allocates its GPUs through DRA only when nodes with the AMD GPU DRA driver are the only ones with its GPUs. DRA allocations count against `requests.amd.com/gpu` quotas only while the DeviceClass maps `amd.com/gpu`; see [GPU quotas](security.md#gpu-quotas) before adding DRA nodes.

The device plugin and the DRA driver don't see each other's allocations. Before the DRA driver takes over a node's GPUs from the device plugin, move the GPU pods off the node and stop the device plugin there; otherwise a DRA pod can get a GPU a running pod still uses (see [Accelerator allocation](../concepts/runtime-config.md#accelerator-allocation)).

### 6. Verify

```bash
kubectl get pods -n aim-system
kubectl get aimservice --all-namespaces
kubectl get aimprofileset,aimclusterprofileset -A
```

Investigate `BaseImageUnresolved` before changing or deleting existing
profiles. The controllers retain existing managed profiles and inference
resources while runtime-image lineage is unresolved.

## Rollback

Before you roll back, while the new operator still runs:

1. Annotate every AIMService that has neither `spec.profile` nor the
   `aim.eai.amd.com/reconciler-pipeline: profile` annotation, including
   services created after the upgrade with only `spec.model.name`. v0.2.7
   moves such a service back to the template pipeline. Without a matching
   template it reports `Pending` or `Failed`; with one, including a template
   that v0.2.7 creates again for an image model, v0.2.7 can rewrite its
   InferenceService and roll its pods.

   ```bash
   kubectl get aimservices --all-namespaces -o json \
     | jq -r '.items[] | select(.spec.profile == null
         and .metadata.annotations["aim.eai.amd.com/reconciler-pipeline"] != "profile")
         | "\(.metadata.namespace) \(.metadata.name)"' \
     | while read -r namespace name; do
         kubectl annotate aimservice "${name}" -n "${namespace}" --overwrite \
           aim.eai.amd.com/reconciler-pipeline=profile
       done
   ```

2. Set `discovery.createServiceTemplates: false` on every AIMModel and
   AIMClusterModel with `spec.image`, including models created after the
   upgrade and models you removed the field from. It defaults to `true`, so
   v0.2.7 otherwise creates AIMServiceTemplates for them again:

   ```bash
   kubectl get aimmodels --all-namespaces -o json \
     | jq -r '.items[] | select(.spec.image and .metadata.annotations["aim.eai.amd.com/legacy-auto-custom-spec"] == null)
         | "\(.metadata.namespace) \(.metadata.name)"' \
     | while read -r namespace name; do
         kubectl patch aimmodel "${name}" -n "${namespace}" --type merge \
           -p '{"spec":{"discovery":{"createServiceTemplates":false}}}'
       done
   kubectl get aimclustermodels -o json \
     | jq -r '.items[] | select(.spec.image) | .metadata.name' \
     | while read -r name; do
         kubectl patch aimclustermodel "${name}" --type merge \
           -p '{"spec":{"discovery":{"createServiceTemplates":false}}}'
       done
   ```

3. Delete each AIMModel with the `aim.eai.amd.com/legacy-auto-custom-spec`
   annotation whose AIMService no longer has `spec.model`. v0.2.7 panics, and
   recovers, on every reconcile of such a model, and never reconciles it:

   ```bash
   kubectl get aimservices,aimmodels --all-namespaces -o json \
     | jq -r '[.items[] | select(.kind == "AIMService" and .spec.model != null)
         | "\(.metadata.namespace)/\(.metadata.name)"] as $with_model
       | .items[] | select(.kind == "AIMModel"
           and .metadata.annotations["aim.eai.amd.com/legacy-auto-custom-spec"] != null
           and ("\(.metadata.namespace)/\(.metadata.labels["aim.eai.amd.com/service"])" | IN($with_model[]) | not))
       | "\(.metadata.namespace) \(.metadata.name)"' \
     | while read -r namespace name; do
         kubectl delete aimmodel "${name}" -n "${namespace}"
       done
   ```

Then roll back both Helm releases, the operator first, then restart the operator:

```bash
helm rollback aim-engine -n aim-system
helm rollback aim-engine-crds -n aim-system
kubectl wait --for=condition=Established --timeout=60s \
  crd/aimservicetemplates.aim.eai.amd.com \
  crd/aimclusterservicetemplates.aim.eai.amd.com \
  crd/aimtemplatecaches.aim.eai.amd.com
kubectl rollout restart deployment/aim-engine-controller-manager -n aim-system
kubectl rollout status deployment/aim-engine-controller-manager -n aim-system --timeout=5m
```

Without a revision, `helm rollback` returns to the previous revision;
`helm history` lists the others. If an upgrade failed and you ran it again, the
previous revision is the failed attempt, whose manifest has the new version.
Pass the revision of the version you roll back to instead, for example
`helm rollback aim-engine 1 -n aim-system`. Look up the `aim-engine-crds`
revision in its own history: the two releases have separate histories, so the
numbers can differ. If you install the CRDs with kubectl, replace
the second command with `kubectl apply --server-side -f crds.yaml`, using the
`crds.yaml` of the release you roll back to.

The operator chart goes first because its manifest contains a v1alpha2
`AIMClusterRuntimeConfig`, which v0.2.7's CRDs don't serve: once they are
back, `helm rollback aim-engine` can't read the manifest of the operator
release's latest revision. It fails with
`no matches for kind "AIMClusterRuntimeConfig" in version "aim.eai.amd.com/v1alpha2"`,
and still adds a `pending-rollback` revision, so `helm rollback aim-engine`
without a revision would now return to the new version. Apply the CRDs of the
version you upgraded to again, then run the commands again, passing each
release's v0.2.7 revision from `helm history`.

v0.2.7 needs the template CRDs and v1alpha1 AIMService, AIMModel and
AIMClusterModel, so until the CRDs are rolled back its pod exits on
`no matches for kind "AIMTemplateCache"`, and the rolling update keeps the
new operator running. That's why the operator rollback has no `--wait`.
The restart replaces the crash-looping pod once the CRDs are back.

An operator that predates `spec.caching.env` reads download settings only from the runtime config `spec.env`. If you roll back after removing them from `spec.env`, add them back.

If you [kept the template CRDs](#remove-the-template-crds) and haven't removed
them yet, the current CRDs release no longer includes them, so
`helm rollback aim-engine-crds` fails with
`no CustomResourceDefinition with the name ... found`. Upgrade the CRDs release
to the chart version you roll back to instead. Helm adopts the kept CRDs,
because they still carry the release's labels and annotations. This also works
after a failed rollback:

```bash
helm upgrade aim-engine-crds oci://docker.io/amdenterpriseai/aim-engine-crds-chart \
  --version <previous-version> \
  --namespace aim-system
```

Between the CRDs rollback and the restart, the new operator runs on the
v0.2.7 CRDs. It logs failed applies, such as
`.spec.baseImageRef: field not declared in schema`, and deletes nothing.

v0.2.7 doesn't restore everything; see [Rollback limits](#rollback-limits).

## Artifact, runtime config and model source versions

This release serves `AIMArtifact`, `AIMRuntimeConfig`, `AIMClusterRuntimeConfig`
and `AIMClusterModelSource` at `aim.eai.amd.com/v1alpha2`. `v1alpha1` still
applies, and the API server returns a deprecation warning that names
`aim.eai.amd.com/v1alpha2`. The next release stops serving `v1alpha1` for these
kinds. Switch GitOps manifests, Helm charts and scripts to `v1alpha2` now.

Upgrade the CRDs before the operator, as in
[Update CRDs first](#2-update-crds-first). The chart manifest contains a
v1alpha2 `AIMClusterRuntimeConfig`, so that object applies only after the new
CRDs are established.

## Version Compatibility

AIM Engine follows semantic versioning. Within a major version:

- CRD changes are additive (new optional fields). This release is an
  exception: it removes the template CRDs and stops serving `v1alpha1` for
  `AIMService`, `AIMModel` and `AIMClusterModel`
- Existing resources continue to work without modification, except the ones
  the [Migration window](#migration-window) replaces
- API group is `aim.eai.amd.com`. Every AIM kind serves `v1alpha2`.
  `AIMArtifact`, `AIMRuntimeConfig`, `AIMClusterRuntimeConfig` and
  `AIMClusterModelSource` also still serve deprecated `v1alpha1` (see
  [Artifact, runtime config and model source versions](#artifact-runtime-config-and-model-source-versions)).

The minimum supported Kubernetes version is **1.32** (see [Prerequisites](../getting-started/installation.md#prerequisites)).

### Profile YAML contract backfill

Current operators record the source runtime's profile-YAML codec, modeled-field presence, and opaque runtime extensions on discovered and derived profiles with the `aim.eai.amd.com/profile-yaml-contract` annotation. Profiles created by an older operator may not have this annotation. Generated and independently hand-authored profiles use the current strict `accelerator_*` v1 format. Discovered and derived profiles do not guess: runtime projection retains any existing runtime and reports the missing contract until the owning producer backfills the annotation.

After upgrading an installation that still serves legacy runtimes requiring `gpu` / `gpu_count`, allow the owning `AIMModel`, `AIMClusterModel`, `AIMProfileSet`, or `AIMClusterProfileSet` to reconcile. Existing projected runtimes remain untouched while the contract is unknown, avoiding a transient rewrite to the strict schema. Reconcile upstream image-backed models before real-profile-backed profile sets so the sets inherit the recovered source contract. If an object is not backfilled through normal reconciliation, update the owning resource in a way that its controller watches, or restart the operator to enqueue its resources again. You can audit profiles that still lack the contract with:

```bash
kubectl get aimprofile -A -o json | \
  jq -r '.items[] | select(.metadata.annotations["aim.eai.amd.com/profile-yaml-contract"] == null) | [.metadata.namespace, .metadata.name] | @tsv'

kubectl get aimclusterprofile -o json | \
  jq -r '.items[] | select(.metadata.annotations["aim.eai.amd.com/profile-yaml-contract"] == null) | .metadata.name'
```

Generated and independently hand-authored profiles have no source YAML to inspect and continue to use the strict canonical format by design.

After the contract is backfilled, AIM Engine reconciles the projected ServingRuntime and ConfigMap automatically. Existing predictor pods are not rolled by a ConfigMap data update and must be restarted to read the corrected startup profile. Newly created pods, including scale-from-zero pods, use the corrected projection. For an AIMService, restart its predictor pods with:

```bash
kubectl delete pod -n <namespace> \
  -l aim.eai.amd.com/service=<service-name>
```

### Env for profile services

The `spec.env` of a runtime config and of the `AIMService` itself now reaches the inference container of an `AIMService` in the profile pipeline (`spec.profile`). Before, only template-based services received it. The AIMService `spec.env` wins over the profile `containerEnv`, which wins over the runtime config env. The operator-owned variables and the profile `engineEnv` win over all of them (see [Inference container env](../concepts/runtime-config.md#inference-container-env)). After the upgrade, the inference pods of each profile service that gets a variable from its runtime config or its `spec.env` restart once. A service whose `spec.env` sets a variable that the profile `containerEnv` also sets gets the `spec.env` value when both are literal values. Other services do not restart. AIM Engine sets no rollout strategy, so the predictor Deployment uses the KServe default: a rolling update with `maxSurge` and `maxUnavailable` of 25%, unless the KServe `deploy` configuration sets `deploymentRolloutStrategy`. With fewer than four replicas, this starts each new pod before it stops an old one, so a GPU service needs free GPUs for its new pods. Until the GPUs are free, the new pods stay `Pending` and the old pods continue to serve.

Before the upgrade, examine the env that profile services will get. To list the runtime configs and the profile services that set `spec.env`:

```bash
kubectl get aimclusterruntimeconfig -o json | \
  jq -r '.items[] | select(.spec.env != null) | .metadata.name'
kubectl get aimruntimeconfig -A -o json | \
  jq -r '.items[] | select(.spec.env != null) | [.metadata.namespace, .metadata.name] | @tsv'
kubectl get aimservice -A -o json | \
  jq -r '.items[] | select(.status.reconcilerPipeline == "profile" and .spec.env != null) | [.metadata.namespace, .metadata.name] | @tsv'
```

### Download filters declared by AIM images

AIM images can declare the files their model needs with `download_filter` in their profile YAML, and discovered profiles carry it onto their model source as `downloadFilter`. Upgrading the operator does not change profiles discovered from images that make no declaration.

A profile's model source changes when the operator first reads a declaration for it. Usually that is the discovery of an image or image version that declares one. If the cluster discovered such an image under an earlier release, the declaration is applied by the first reconcile of its `AIMModel` or `AIMClusterModel` after the upgrade, because profiles are rebuilt from the stored discovery results.

When a model source gains a filter, the filter becomes part of its artifact's identity, so the profile cache creates a new `AIMArtifact` under a new name and downloads the model again. An existing artifact with `downloadFilter: {}` in its own spec holds the whole repository and keeps serving the source, so no second download happens.

Artifacts downloaded through a runtime config filter are not reused this way, even when that filter was `downloadFilter: {}`, the documented workaround for repositories with required subdirectories. Such an artifact has no filter in its spec: the runtime config filter is applied at download time and not recorded, and it may have changed since. The cache cannot tell what the artifact holds, so a source that gains a declaration downloads again, even if the artifact already holds every file. For large models plan for the transfer time and for storage for a second copy, and reclaim the old artifact afterwards as described below.

Otherwise the cache keeps serving the artifact it already lists in `status.artifacts` while the new one downloads, as long as that artifact is still `Ready`. The cache and its services stay `Ready`, and the cache's `ArtifactsReplacing` condition names both artifacts and reports the replacement's status, or its error if it fails or stalls. The namespace needs storage for both copies until the old one is deleted. The served artifact is never evicted to make room: under an artifact storage quota without enough space, the replacement is blocked with `StorageQuotaExceeded` until you free space or raise the quota. When the new artifact is `Ready`, the cache switches `status.artifacts` to it, sets `ArtifactsReplacing` to `False` with reason `ArtifactsReplaced`, and emits an event naming the old and new artifacts. Services then roll over to the new artifact's volume. See [Replacing an artifact](../concepts/caching.md#replacing-an-artifact).

The old artifact and its PVC stay behind after the switch. A shared artifact has no owner, and a dedicated artifact is owned by its cache and deleted only with it. Profile cache cleanup removes only artifacts that are not `Ready`, and only while the cache itself is being deleted. Deleting the old artifact before the switch takes the cache out of service until the new download finishes. To reclaim the storage:

1. Wait until the switch has happened: the cache's `status.artifacts` names the new artifact and no longer lists the old one. `status.artifacts` is the check to rely on. `ArtifactsReplacing` turns `False` with reason `ArtifactsReplaced` after a switch, but stays `True` while another model source of the same profile is still being replaced:

   ```bash
   kubectl get aimprofilecache -n <namespace> <profile-cache-name> \
     -o jsonpath='{.status.artifacts}' | jq
   kubectl get aimprofilecache -n <namespace> <profile-cache-name> \
     -o jsonpath='{.status.conditions[?(@.type=="ArtifactsReplacing")]}' | jq
   ```

2. Confirm that no other cache still lists the old artifact. Shared artifacts serve every cache with a matching source, and a profile cache that has not switched yet still serves the old one. This should print nothing:

   ```bash
   kubectl get aimprofilecache -n <namespace> -o json | \
     jq -r '.items[] | .metadata.name as $cache
       | (.status.artifacts // {})[] | select(.name == "<old-artifact-name>") | $cache'
   ```

3. If the old artifact has an adapter disk, confirm that no LoRA `AIMService` still mounts it. A service moves to the new artifact's adapter disk only once its adapters are staged there. This should print nothing:

   ```bash
   OLD_PVC=$(kubectl get aimartifact -n <namespace> <old-artifact-name> \
     -o jsonpath='{.status.adapterPersistentVolumeClaim}')
   kubectl get aimservices -n <namespace> -o json | \
     jq -r --arg pvc "$OLD_PVC" '.items[]
       | select($pvc != "" and .status.adapterDiskPersistentVolumeClaim == $pvc) | .metadata.name'
   ```

4. Delete the old artifact:

   ```bash
   kubectl delete aimartifact -n <namespace> <old-artifact-name>
   ```

### Pod Security for operator Jobs on OpenShift

The Jobs that the operator creates now meet the Pod Security Standard `restricted` (see [Operator Jobs](security.md#operator-jobs)). The size check, download and adapter Jobs set the `RuntimeDefault` seccomp profile, and the `AIMModel` and `AIMClusterModel` discovery Job runs as UID 65532 instead of root.

An OpenShift installation that followed an earlier version of the [OpenShift guide](openshift.md) granted only `anyuid` to the model namespace. After the upgrade, `anyuid` refuses the size check, download and adapter Jobs because it allows no seccomp profile, and the default restricted SCC refuses their UID 1000. The default restricted SCC also refuses the `AIMClusterModel` discovery Job in the operator namespace, because UID 65532 is outside the namespace UID range. Before you upgrade the operator, grant the built-in `nonroot-v2` SCC to the service accounts that run these Jobs. With the namespaces and accounts of the OpenShift guide:

```bash
oc adm policy add-scc-to-user nonroot-v2 -z default -n aim-models
oc adm policy add-scc-to-user nonroot-v2 -z default -n aim-system
```

Keep the `anyuid` grant for the predictor. If your models set `spec.serviceAccountName` or run in other namespaces, grant `nonroot-v2` to those service accounts.

### Resources of the model download Job

The model download Job now sets its own CPU and memory requests: `500m` CPU and `1Gi` memory, with no CPU or memory limit (see [Download Job resources](../concepts/caching.md#download-job-resources)). Earlier versions set none, so the namespace `LimitRange` gave the values.

After the upgrade, the API server refuses new download Pods in a namespace that has one of these:

- A `LimitRange` with a default CPU limit below `500m` or a default memory limit below `1Gi`. The container has no limits of its own, so it gets the defaults, and a default is lower than the request.
- A `LimitRange` `min` above these requests, or a `maxLimitRequestRatio` that these requests and the `LimitRange` default limits do not meet.
- A `ResourceQuota` on `requests.cpu` or `requests.memory` without room for these requests for each download that runs at the same time.

A refused download does not start, and the download Job shows the refusal in its events. Download Jobs that exist before the upgrade keep their resources.

Before you upgrade the operator, examine the `LimitRange` and `ResourceQuota` objects in the namespaces where models are downloaded:

```bash
kubectl get limitrange -A -o yaml
kubectl get resourcequota -A
```

If a namespace is affected, set `spec.artifact.downloadJobResources` to values that the namespace admits, in the `AIMRuntimeConfig` of that namespace or in the `AIMClusterRuntimeConfig`. With the Helm chart, set `clusterRuntimeConfig.spec.artifact.downloadJobResources`. To keep the earlier behavior, where the `LimitRange` decides, set `downloadJobResources: {}`. When a `LimitRange` default limit is the cause, you can also raise it to at least `500m` CPU or `1Gi` memory.

### Deprecated `AIMProfileCache.spec.requiresAdapterDisk`

`AIMProfileCache.spec.requiresAdapterDisk` has no effect. Existing caches and
manifests that set it remain valid, and no action is needed. An adapter-enabled
v1alpha2 `AIMService` now adds `spec.adapterDisk` to the base model `AIMArtifact`
its `AIMProfileCache` resolves, including an `AIMArtifact` that was first cached
without one. Setting the field on a cache no longer adds an adapter disk to its
artifacts ahead of an adapter-enabled service. See
[LoRA adapters](../guides/lora-adapters.md).

### Metrics collector for autoscaled services

By default, KServe still creates the `OpenTelemetryCollector` `<isvc-name>-predictor` of each service with `spec.autoScaling.metrics`, and nothing changes at the upgrade. With the new runtime config field [`podMetricsCollector.provider: AIMEngine`](../concepts/runtime-config.md#pod-metrics-collector), in an AIMService, a namespace `AIMRuntimeConfig` or the `AIMClusterRuntimeConfig`, AIM Engine creates the collector instead. Its sidecar runs without privilege escalation and drops all capabilities, so these services can run in a namespace that enforces the Pod Security Standard `restricted` (see [Restricted Pod Security](../guides/restricted-pod-security.md#autoscaling-sidecar)). For the whole cluster, set the Helm value `clusterRuntimeConfig.spec.podMetricsCollector.provider=AIMEngine`. For the services that get the provider, at the upgrade or later:

- **Takeover:** AIM Engine stops passing `spec.autoScaling` to the InferenceService, deletes the collector that KServe created, and creates its own under the same name. Running predictor pods keep their sidecar and do not restart. A pod that is created in the few seconds between the two steps gets the sidecar of KServe's collector while that collector is terminating, or no sidecar once it is gone. In a namespace that enforces `restricted`, Pod Security admission refuses the first kind and the ReplicaSet creates the pod again; a pod without the sidecar sends no metrics until it is replaced. The OpenTelemetry Operator's finalizer keeps the KServe collector until the operator has removed it. If it is still there after two minutes, the service's `OpenTelemetryCollectorReady` condition is `False` with reason `OpenTelemetryCollectorHandoverStuck`; check that the OpenTelemetry Operator is running.
- **KServe collector settings:** the `opentelemetryCollector` settings of the KServe `inferenceservice-config` ConfigMap no longer apply to AIMService predictors:
  - `metricReceiverEndpoint`: the sidecars send the metrics to the new Helm value `scaleFromZero.receiverEndpoint` (default `keda-otel-scaler.keda.svc:4317`). If you changed `metricReceiverEndpoint` in KServe, set `scaleFromZero.receiverEndpoint` to the same value.
  - `scrapeInterval` and `resource`: fixed at the KServe defaults, with no Helm value. The sidecar scrapes every `5s`, requests `200m` CPU and `512Mi` memory, and is limited to `1` CPU and `2Gi` memory. If you lowered these values in KServe, every new predictor pod of an autoscaled service requests more CPU and memory than before, and a `ResourceQuota` of the namespace can refuse the pod. Check the quotas and the free memory of the nodes before you set the provider.
  - `metricScalerEndpoint`: did not apply before either. The ScaledObject that AIM Engine creates uses `scaleFromZero.scalerAddress`.
- **OpenTelemetry Operator:** AIM Engine checks at startup whether the cluster serves the `OpenTelemetryCollector` API. Without it, a service with `spec.autoScaling.metrics` is `Failed` with `ConfigValid=False`, and AIM Engine does not update its InferenceService. Install the OpenTelemetry Operator before you set the provider, or restart AIM Engine after you install it.
- **Refused pods:** predictor pods that Pod Security admission refused before are created at the next retry of their ReplicaSet, which can take up to about 16 minutes. To retry at once, run `kubectl rollout restart deployment/<isvc-name>-predictor -n <namespace>`.

To go back to KServe's collector, remove the provider or set it to `KServe`. AIM Engine passes `spec.autoScaling` to the InferenceService again, and KServe replaces the collector with its own without restarting running pods, as after a [rollback](#rollback).

Both collectors forward only the metrics in `metricNames`. A metric that sets `query` without `metricNames` receives no data; such a service has the condition `PodMetricsForwarded=False` with reason `QueryMetricsNotListed`. List the metrics that each query reads in `metricNames`.

### Registry credentials for image inspection

The operator reads image metadata for `AIMModel` and `AIMClusterModel`, and lists tags for `AIMClusterModelSource`, with the credentials in the resource's `imagePullSecrets` only. Earlier versions also tried the Amazon ECR, Azure Container Registry and Google credential helpers whenever a resource listed `imagePullSecrets`, which could authenticate with the operator pod's cloud identity: workload identity, or the node's instance role or managed identity. See [Model discovery secrets](../guides/private-registries.md#model-discovery-secrets).

Resources that list `imagePullSecrets` for an image in ECR, Azure Container Registry or Google Artifact Registry, and whose pull secret holds no credential for that registry, lose access after the upgrade:

- An `AIMModel` or `AIMClusterModel` reports `AuthValid=False` with reason `ImagePullAuthFailure`. Its discovery Job still runs, because the kubelet pulls it with the node's credentials.
- An `AIMClusterModelSource` reports `SomeFiltersFailed` or `AllFiltersFailed`. The status message counts the failed filters but doesn't include the registry error.

Resources without `imagePullSecrets`, and inference pods, are not affected. To list the resources to check:

```bash
kubectl get aimmodels,aimclustermodels -A \
  -o jsonpath='{range .items[?(@.spec.imagePullSecrets)]}{.kind}{"\t"}{.metadata.namespace}{"\t"}{.metadata.name}{"\t"}{.spec.image}{"\n"}{end}'
kubectl get aimclustermodelsources \
  -o jsonpath='{range .items[?(@.spec.imagePullSecrets)]}{.metadata.name}{"\t"}{.spec.registry}{"\n"}{end}'
```

For each image in ECR (`*.dkr.ecr.*.amazonaws.com`), Azure Container Registry (`*.azurecr.io`) or Artifact Registry (`*-docker.pkg.dev`, `gcr.io`), add a registry credential to the pull secret before you upgrade. ECR authorization tokens expire after 12 hours, so an ECR pull secret needs something that refreshes it, such as the External Secrets Operator `ECRAuthorizationToken` generator.
### Host memory floor of discovered profiles

AIM images can declare the host memory a profile needs with `metadata.min_host_memory_gi` in their profile YAML, and discovered profiles carry it as `spec.minHostMemory` (see [Host memory floor](../concepts/profiles.md#host-memory-floor)). Upgrading the operator does not change profiles discovered from images that make no declaration. If the cluster discovered a declaring image under an earlier release, the floor is applied by the first reconcile of its `AIMModel` or `AIMClusterModel` after the upgrade, because profiles are rebuilt from the stored discovery results.

When a profile gains a floor:

- Its generated memory request rises to the floor, and its generated memory limit to the floor plus the `/dev/shm` size. The predictors of the services that use it restart with the larger values. A `ResourceQuota` on `requests.memory` or `limits.memory` can refuse the new pods.
- If no matching node has that much allocatable memory, the profile reports `NotAvailable`. Services stay bound to it, and its `AIMProfileCache` stays `Ready`, so the predictors keep their model cache. A service whose `spec.resources` fit a node keeps running. A service without a fitting `spec.resources` gets a new predictor pod with the larger request, which cannot be scheduled; setting memory in its `spec.resources` lets it recover.

Before you upgrade, find the discovery results that declare a floor:

```bash
kubectl get configmaps -A -o json | jq -r '.items[] | .metadata as $m | (.data // {}) | to_entries[]
  | select((.key | startswith("profiles.")) and (.value | test("min_host_memory_gi")))
  | "\($m.namespace)/\($m.name) \(.key)"'
```

To keep a service's current memory, set both `requests.memory` and `limits.memory` in its `spec.resources` before you upgrade. Service values win over the floor, so the predictor keeps its memory. Setting only the request keeps the limit that the floor raises. Such a service reports `HostMemoryFloorMet=False` while its limit is below the floor plus `/dev/shm`.

After the upgrade, list the profiles that have a floor and their status:

```bash
kubectl get aimprofiles.aim.eai.amd.com,aimclusterprofiles.aim.eai.amd.com -A -o json | jq -r '.items[]
  | select(.spec.minHostMemory)
  | "\(.kind) \(.metadata.namespace // "-")/\(.metadata.name) minHostMemory=\(.spec.minHostMemory) status=\(.status.status)"'
```

### Explicit limits of EPYC profiles

An EPYC profile (`acceleratorType: cpu` with an `acceleratorModel` starting with `EPYC`) that sets a memory or CPU limit in its `spec.resources` without the matching request resolves differently after the upgrade, so that its pods keep Guaranteed QoS (see [Host memory floor](../concepts/profiles.md#host-memory-floor)):

- **Memory.** Earlier releases replaced the explicit limit with the generated value, twice `VLLM_CPU_KVCACHE_SPACE`, as both request and limit. The explicit limit is now kept and is also the request.
- **CPU.** Earlier releases requested the `acceleratorCount` when the explicit limit was above it. The explicit limit is now also the request.

The profile's `status.resources` changes on its first reconcile after the upgrade, and the predictors of the services that use it restart with the new values. If the new request exceeds every matching node's allocatable memory or CPU, the profile reports `NotAvailable`. A `ResourceQuota` can refuse the new pods. Profiles that set both the request and the limit, or neither, are unchanged, and so are other CPU profiles.

Before you upgrade, find the affected profiles:

```bash
kubectl get aimprofiles.aim.eai.amd.com,aimclusterprofiles.aim.eai.amd.com -A -o json | jq -r '.items[]
  | select(.spec.acceleratorType == "cpu" and ((.spec.acceleratorModel // "") | startswith("EPYC")))
  | (.spec.resources // {}) as $r
  | [("memory", "cpu") | select(($r.limits // {})[.] != null and ($r.requests // {})[.] == null)] as $keys
  | select($keys | length > 0)
  | "\(.kind) \(.metadata.namespace // "-")/\(.metadata.name) limits without requests: \($keys | join(","))"'
```

To keep a profile's current values, set the request next to the limit in its `spec.resources` before you upgrade. For memory, an earlier release applies neither value unless the request is set, so set both to the values in the profile's `status.resources`.

### Caches of NotAvailable profiles

The `AIMProfileCache` of a profile that no node fits, by accelerator labels or resources, now becomes `Ready` once its artifacts are, with `ProfileReady=False / HardwareNotAvailable`. Earlier releases kept such a cache `NotAvailable`. This applies to every such profile, with or without a host memory floor. After the upgrade:

- A service whose `spec.resources` fit a node, and that waited at `ProfileCacheNotReady`, creates its InferenceService and starts predictor pods, which take accelerators.
- Predictors that kept running after their profile turned `NotAvailable` had lost the model cache mount. The profile's ServingRuntime mounts it again, so they restart once.

To find these caches after the upgrade:

```bash
kubectl get aimprofilecaches.aim.eai.amd.com -A -o json | jq -r '.items[]
  | select(any(.status.conditions[]?; .type == "ProfileReady" and .reason == "HardwareNotAvailable"))
  | "\(.metadata.namespace)/\(.metadata.name) profile=\(.spec.profileName) status=\(.status.status)"'
```

## Migration window

This release removes the template serving path: the template pipeline for
`AIMService`, the `AIMServiceTemplate`, `AIMClusterServiceTemplate` and
`AIMTemplateCache` kinds, and template output from `AIMModel` and
`AIMClusterModel`. It also stops serving `aim.eai.amd.com/v1alpha1` for
`AIMService`, `AIMModel` and `AIMClusterModel`. Prepare the cluster on v0.2.7
or a later 0.2.x release, while the template path still works, and upgrade
only when the upgrade preflight passes:

1. Check that the cluster runs the [minimum version](#minimum-version).
2. [Run the upgrade preflight](#run-the-upgrade-preflight) to see what is left
   to do.
3. [Move template services](#move-template-services) to the profile pipeline.
4. Replace any [unservable services](#replace-unservable-services) and
   [models without a native path](#replace-models-without-a-native-path) the
   preflight lists.
5. [Delete template objects](#delete-template-objects).
6. [Remove stale v1alpha1 owner references](#remove-stale-v1alpha1-owner-references).
7. [Update v1alpha1 manifests](#update-v1alpha1-manifests) in GitOps
   repositories and scripts.
8. Rerun the preflight until it passes. Then upgrade the CRDs before the
   operator, as in [Upgrade Procedure](#upgrade-procedure).
9. [Remove the template CRDs](#remove-the-template-crds) if you install with
   kubectl, or kept them with Helm.

### Minimum version

Upgrade from v0.2.7 or later. If the cluster runs an older release, upgrade to
the latest 0.2.x release first and let it reconcile your resources. v0.2.7 is
the first release that records `status.reconcilerPipeline` on every AIMService
and rewrites v1alpha1 owner references to v1alpha2. The steps below rely on
both. Run them on that release: its operator serves both pipelines and moves
a service to the profile pipeline in place.

The preflight reads the operator version from the image tag of the `manager`
container in the `aim-engine-controller-manager` Deployment, in any namespace.
It also checks that every AIMService has `status.reconcilerPipeline`. If the
image reference has no version tag, for example when it is pinned by digest
only, or the Deployment has a different name, the preflight can't read the
version. It then prints a `MANUAL [minimum-version]` line instead of failing:
confirm by hand that the operator runs v0.2.7 or later. The
`status.reconcilerPipeline` check still blocks in that case.

### Run the upgrade preflight

The preflight script ships with each release. Download it from the release you
upgrade to, and run it with the kubectl context of the cluster:

```bash
curl -fsSLO https://github.com/amd-enterprise-ai/aim-engine/releases/download/<release-tag>/upgrade-preflight.sh
bash upgrade-preflight.sh
```

It needs `kubectl` 1.28 or later, with permission to get and list the
resources below, Deployments and pods in all namespaces, and to get the
AIMService, AIMServiceTemplate, AIMClusterServiceTemplate and AIMTemplateCache
CustomResourceDefinitions, and `jq` 1.6 or later. It only reads from the
cluster. It exits with 0 when every blocking check passes, 1 when any fails,
and 2 when it can't run: a required tool is missing, or kubectl can't read
what every check needs, for example while an aggregated API such as
metrics-server is unavailable. If the preflight can't list a resource,
each check that reads it fails with the resource and kubectl's error: fix the
permission and rerun. Each `FAIL` line names the check, the object and the
section of this guide that fixes it:

| Check | Fails when | Section |
|---|---|---|
| `minimum-version` | The operator is older than v0.2.7, or an AIMService has no `status.reconcilerPipeline` | [Minimum version](#minimum-version) |
| `template-pipeline-services` | An AIMService is not on the profile pipeline, or hasn't finished moving: its InferenceService lacks the `aim.eai.amd.com/profile` label, or one of its predictor pods without that label hasn't finished. A service whose `aim.eai.amd.com/migration-preserve-inference-service-uid` and `aim.eai.amd.com/migration-preserve-inference-service-generation` annotations match its InferenceService's UID and its own generation keeps that InferenceService and its pods unchanged, so neither counts. A service that is only unhealthy, for example with no InferenceService or with Pending or crash-looping pods, passes. Also fails for each pod that still mounts the PVC of an AIMArtifact owned by an AIMTemplateCache | [Move template services](#move-template-services) |
| `unservable-services` | An AIMService uses `spec.model.custom`, or `spec.template` without `spec.model` or `spec.profile` | [Replace unservable services](#replace-unservable-services) |
| `models-without-native-path` | An AIMModel or AIMClusterModel uses `spec.custom`, `spec.customTemplates` or `spec.modelSources`; is an image model with `spec.aimId` or `spec.discovery.extractMetadata: false`; or was generated for an inline custom service | [Replace models without a native path](#replace-models-without-a-native-path) |
| `template-objects` | An AIMServiceTemplate, AIMClusterServiceTemplate or AIMTemplateCache exists | [Delete template objects](#delete-template-objects) |
| `template-finalizers` | An AIMService or AIMTemplateCache has a template cleanup finalizer | [Delete template objects](#delete-template-objects) |
| `stale-owner-references` | An InferenceService, HTTPRoute, ScaledObject, PVC, Job, ConfigMap, AIMArtifact, AIMProfile, AIMProfileCache or AIMModel is owned by a v1alpha1 AIMService, AIMModel, AIMClusterModel or template object. Each line ends with the `kubectl patch` command that fixes the reference | [Remove stale v1alpha1 owner references](#remove-stale-v1alpha1-owner-references) |
| `runtime-config-download-env` | After the CRD update, the `spec.env` of an AIMRuntimeConfig or AIMClusterRuntimeConfig sets a download variable that its `spec.caching.env` doesn't: `HF_TOKEN`, `HF_ENDPOINT`, an `AIM_DOWNLOADER_*`, `AIM_S3_*` or `AWS_*` variable, or `HTTP_PROXY`, `HTTPS_PROXY` or `NO_PROXY` in upper or lower case. Before the CRD update, each of these names is an `INFO` line | [Move download settings to `spec.caching.env`](#4-move-download-settings-to-speccachingenv) |

`INFO` lines list Dedicated template caches with their sizes (see
[Cache outcomes](#cache-outcomes)), services and models whose settings the
move drops (see [Move template services](#move-template-services)), and the
download variables in a runtime config `spec.env` (see
[Move download settings to `spec.caching.env`](#4-move-download-settings-to-speccachingenv)). After the
CRD update, they also list the download variables that both `spec.env` and
`spec.caching.env` set: remove those from `spec.env` unless inference
containers need them. `MANUAL` lines name what the script can't
check and you confirm by hand: the operator version when it can't be read (see
[Minimum version](#minimum-version)), and v1alpha1 manifests outside the
cluster (see [Update v1alpha1 manifests](#update-v1alpha1-manifests)). They
don't block.

If all three template CRDs carry `helm.sh/resource-policy=keep`, as in
[Remove the template CRDs](#remove-the-template-crds), the `template-objects`
and `template-finalizers` findings, and owner references to template objects,
are `MANUAL` lines for the cleanup after the upgrade. Services that haven't
finished moving, pods that still mount a template cache's PVC, and v1alpha1
AIMService, AIMModel or AIMClusterModel owner references still block.

Once the new CRDs are applied, the AIMService CRD no longer serves v1alpha1.
The preflight then only fails while the operator still runs v0.2.7 or older
(`operator-upgraded`), while template objects are left (`template-objects`),
or while a runtime config `spec.env` sets a download variable that its
`spec.caching.env` doesn't (`runtime-config-download-env`). Otherwise it ends
with an `Already upgraded` line and exits 0.

### Move template services

v0.2.7 selects the pipeline of each AIMService from its spec:

- `spec.profile`, or the annotation
  `aim.eai.amd.com/reconciler-pipeline: profile`, selects the profile pipeline.
- Otherwise `spec.model.name`, `spec.model.image`, `spec.model.custom` and
  `spec.template` select the template pipeline.
- `status.reconcilerPipeline` records the active pipeline.

Move each service the `template-pipeline-services` check lists by adding the
annotation. The profile pipeline ranks the AIMProfiles of the service's model
by status, primary flag, type and version. With `spec.model.image`, it first
uses or creates an AIMModel for the image. By default it only auto-selects
`optimized` profiles.

If the service sets `spec.template.allowUnoptimized: true`, first allow
unoptimized profiles too, and filter on the template's accelerator: otherwise
optimized GPU profiles rank first, and a CPU service moves to a GPU. Patch
before you annotate, because the annotation alone moves the service with the
default selector. For a template that requests no GPU:

```bash
kubectl patch aimservice <service> -n <namespace> --type merge \
  -p '{"spec":{"profile":{"selector":{"minimumType":"unoptimized","acceleratorType":"cpu"}}}}'
```

For a GPU template, replace `"acceleratorType":"cpu"` with
`"acceleratorModel":"<model>"`, using the template's `spec.hardware.gpu.model`,
for example `MI300X`.

The selected profile can still differ from the template, for example in GPU
count, precision or metric. Add `acceleratorCount`, `precision` or `metric` to
the selector to match them, or set `spec.profile.name` to run one specific
profile.

The profile pipeline doesn't read `spec.template` or `spec.overrides` of the
service, or `spec.env` and `spec.resources` of its AIMModel or
AIMClusterModel, so the move drops whatever else they set. Templates that an
AIMModel or AIMClusterModel generated only copy the model. Before you annotate,
check what the template sets, with the first command for an AIMServiceTemplate
or the second for an AIMClusterServiceTemplate:

```bash
kubectl get aimservicetemplate <template> -n <namespace> -o jsonpath='{.spec}'
kubectl get aimclusterservicetemplate <template> -o jsonpath='{.spec}'
```

Carry each setting over:

| Template, service or model field | Where it goes on v0.2.7 |
|---|---|
| template `resources`, `runtimeConfigName`, `imagePullSecrets`, `serviceAccountName` | the same fields on the AIMService |
| template `caching.env` | the AIMService's `spec.caching.env`, or the hand-written AIMProfile's `spec.caching.env` |
| template `customProfile.engineArgs`, `customProfile.envVars` and `env` | a hand-written AIMProfile's `spec.engineArgs`, `spec.engineEnv` and `spec.containerEnv`, selected with `spec.profile.name` |
| download variables, such as `HF_TOKEN` or `AIM_DOWNLOADER_PROTOCOL`, in the template `env` or the service `spec.env` | the AIMService's `spec.caching.env`, or for the template `env` the hand-written AIMProfile's `spec.caching.env` |
| service `spec.overrides` (metric, precision, hardware) | `spec.profile.selector` (`metric`, `precision`, `acceleratorModel`, `acceleratorCount`) |
| model `spec.env` | the model's `spec.profiles.overrides.containerEnv` for every derived profile, or an AIMService's `spec.profileOverrides.containerEnv` for one service |
| model `spec.resources` | the AIMService's or the AIMProfile's `spec.resources` |

A template cache downloads with the template `env` and the service `spec.env`
as well as the `caching.env` fields. A profile cache uses the AIMProfile's and
the AIMService's `spec.caching.env` and the model source `env` instead, so a
download variable left in the template `env` or the service `spec.env` doesn't
reach the downloads of a moved service. That matters when its profile
cache downloads the weights, as a Dedicated one does (see
[Cache outcomes](#cache-outcomes)). Keep a variable in `spec.containerEnv` as
well if the inference container needs it.

On v0.2.7, a moved service runs without its own `spec.env` and the `spec.env`
of its AIMRuntimeConfig and AIMClusterRuntimeConfig. After the upgrade, both
reach its inference container again (see
[Inference container env](../concepts/runtime-config.md#inference-container-env)
and [Env for profile services](#env-for-profile-services)). If the service
needs them between the move and the upgrade, set them in
`spec.profileOverrides.containerEnv`. That creates an overlay profile. With a
Dedicated cache, the overlay profile's cache downloads the weights again.

The preflight prints an `INFO [template-settings]` line for each service whose
hand-written template sets `customProfile`, `env` or `resources`, or that sets
`spec.overrides` or `spec.env`, and for each AIMModel and AIMClusterModel that
sets `spec.env` or `spec.resources`.

Then add the annotation:

```bash
kubectl annotate aimservice <service> -n <namespace> aim.eai.amd.com/reconciler-pipeline=profile
```

The old InferenceService keeps serving until the profile cache is Ready. The
operator then rewrites the same InferenceService in place and adds the
`aim.eai.amd.com/profile` label, which KServe copies to the predictor
Deployment when it rolls new predictor pods. Wait for that label on the
service's predictor Deployment, then for the rollout. If a large download
outlasts the timeout, run it again:

```bash
kubectl wait deployment -n <namespace> --timeout=15m \
  --for=jsonpath='{.metadata.labels.aim\.eai\.amd\.com/profile}' \
  -l aim.eai.amd.com/service=<service>
kubectl rollout status deployment -n <namespace> --timeout=15m \
  -l aim.eai.amd.com/service=<service>,aim.eai.amd.com/profile
```

`kubectl rollout status` succeeds only when every predictor pod runs the new
spec and is ready. Don't wait on the AIMService instead: v0.2.7 reports it
`Running` and `Ready` while any predictor pod is ready.

On GPU clusters, the rollout needs free GPUs for one extra predictor pod: with
fewer than four replicas, the predictor Deployment doesn't stop an old pod
until a new one is ready. Without free GPUs, the new pod stays Pending, the old
pod keeps serving, and `kubectl rollout status` times out. Deleting the old pod
doesn't help: its ReplicaSet recreates it, and the new copy can take the GPUs
back. To finish the move, scale the old ReplicaSet to 0, then delete the
Pending pod. The service is unavailable until the new pod is ready:

```bash
kubectl get replicasets,pods -n <namespace> -l aim.eai.amd.com/service=<service>
kubectl scale replicaset <old-replicaset> -n <namespace> --replicas=0
kubectl delete pod <pending-pod> -n <namespace>
```

The old ReplicaSet is the one with Running pods; the Deployment doesn't scale
it up again. Then run `kubectl rollout status` again.

To move a service back to the template pipeline, remove `spec.profile` if you
added it, and the annotation:

```bash
kubectl patch aimservice <service> -n <namespace> --type json -p '[{"op":"remove","path":"/spec/profile"}]'
kubectl annotate aimservice <service> -n <namespace> aim.eai.amd.com/reconciler-pipeline-
```

This works until you delete the template objects.

v0.2.7 also includes `aim-template-migration`, which plans this move with a
backup and a server-side dry run. It sets `spec.profile.name` to an AIMProfile
that matches the service's template, and the existing InferenceService keeps
running without a rollout. It moves only a narrow set of services with a
Shared template cache and marks the rest manual, including every service with
a Dedicated cache or adapters; move those with the steps above. It isn't
intended for production and has no rollback. This release doesn't include it:
build it from the v0.2.7 tag and follow the
[v0.2.7 runbook](https://github.com/amd-enterprise-ai/aim-engine/blob/v0.2.7/docs/docs/admin/template-migration.md):

```bash
git clone --branch v0.2.7 --depth 1 https://github.com/amd-enterprise-ai/aim-engine.git
cd aim-engine
go build -o /tmp/aim-template-migration ./cmd/aim-template-migration
```

### Cache outcomes

Moving a service creates an AIMProfileCache for it. What happens to the cached
weights depends on the mode of its template cache:

- **Shared**: the profile cache adopts the existing AIMArtifact, so nothing is
  downloaded again. It adopts an artifact with the same model source URI,
  whatever env the artifact was downloaded with. If the profile cache sets a
  storage class, the artifact must have it; a service with adapters needs an
  artifact with an adapter disk; and for an `s3://` source the artifact must use
  the same runtime config.
- **Dedicated**: the template cache owns its artifact, so the profile cache
  downloads the weights again. Both copies use storage until you delete the
  template cache. The preflight's `dedicated-template-caches` lines list these
  artifacts and their sizes, so you can plan the extra space.

### Replace unservable services

The profile pipeline can't serve these service shapes, so the annotation alone
doesn't move them:

- `spec.model.custom`: `spec.model` can't be edited in place, so the service
  switches through `spec.profile`, as in
  [Change a service's model](../concepts/services.md#change-a-services-model).
  Create an AIMModel for the custom weights, as in
  [Custom Models](../guides/custom-models.md), and pick one of its
  AIMProfiles. In one merge patch, remove `spec.model` and set
  `spec.profile.name` to that AIMProfile. Then delete the AIMModel that v0.2.7
  generated for the inline custom input, which has the
  `aim.eai.amd.com/legacy-auto-custom-spec` annotation. Do it right away:
  v0.2.7 can't reconcile that model once the service has no `spec.model`.
  Deleting it also deletes any AIMProfiles it owns, so always use an AIMProfile
  of the new AIMModel:

  ```bash
  kubectl get aimprofile -n <namespace> -l aim.eai.amd.com/source-model=<new-model>
  kubectl patch aimservice <service> -n <namespace> --type merge \
    -p '{"spec":{"model":null,"profile":{"name":"<AIMProfile of the new AIMModel>"}}}'
  kubectl delete aimmodel -n <namespace> \
    -l aim.eai.amd.com/custom-model=true,aim.eai.amd.com/service=<service>
  ```

  The service moves to the profile pipeline and keeps its InferenceService.
  With a Shared cache, the AIMProfileCache adopts the existing AIMArtifact, as
  in [Cache outcomes](#cache-outcomes), so nothing is downloaded again. Wait
  for the rollout as in [Move template services](#move-template-services).
- `spec.template` without `spec.model` or `spec.profile`: create an AIMProfile
  that matches the template, as in [Update v1alpha1 manifests](#update-v1alpha1-manifests),
  and set `spec.profile.name` on the service.

### Replace models without a native path

After the upgrade, AIMModels and AIMClusterModels serve only through the
AIMProfiles they discover or generate. These models produce none:

- `spec.custom`, `spec.customTemplates` or `spec.modelSources`: create a
  v1alpha2 AIMModel as in [Custom Models](../guides/custom-models.md)
  or [Fine-Tuned Models](../guides/fine-tuned-models.md), move the services that
  use the old model to it, then delete the old model.
- `spec.aimId` on an image model: unless the model is a fine-tune, remove the
  field. Discovery reads the AIM ID from the image:

  ```bash
  kubectl patch aimmodel <model> -n <namespace> --type json -p '[{"op":"remove","path":"/spec/aimId"}]'
  ```

- `spec.discovery.extractMetadata: false` on an image model: allow discovery,
  which runs the image in a Job and reads its labels from the registry:

  ```bash
  kubectl patch aimmodel <model> -n <namespace> --type merge -p '{"spec":{"discovery":{"extractMetadata":true}}}'
  ```

- The `aim.eai.amd.com/legacy-auto-custom-spec` annotation: the model was
  generated for a service with `spec.model.custom`. Replacing that service as
  in [Replace unservable services](#replace-unservable-services) deletes the
  model.

For an AIMClusterModel, use `aimclustermodel` and leave out `-n`.

### Delete template objects

First, stop image models from creating templates. Set
`discovery.createServiceTemplates: false` on every AIMModel and AIMClusterModel
with `spec.image`. That includes the models an AIMClusterModelSource
discovered, because the source doesn't update models it has already created.
The commands skip the AIMModels v0.2.7 generated for `spec.model.custom`
services: v0.2.7 fails the service when such a model's spec changes.
[Replace unservable services](#replace-unservable-services) deletes them:

```bash
kubectl get aimmodels --all-namespaces -o json \
  | jq -r '.items[] | select(.spec.image and .metadata.annotations["aim.eai.amd.com/legacy-auto-custom-spec"] == null)
      | "\(.metadata.namespace) \(.metadata.name)"' \
  | while read -r namespace name; do
      kubectl patch aimmodel "${name}" -n "${namespace}" --type merge \
        -p '{"spec":{"discovery":{"createServiceTemplates":false}}}'
    done
kubectl get aimclustermodels -o json \
  | jq -r '.items[] | select(.spec.image) | .metadata.name' \
  | while read -r name; do
      kubectl patch aimclustermodel "${name}" --type merge \
        -p '{"spec":{"discovery":{"createServiceTemplates":false}}}'
    done
```

Then delete the template objects while v0.2.7 still runs. Its finalizers then
clean up, and garbage collection deletes the objects the templates own,
including the PVC of a Dedicated template cache's artifact. So the commands
only delete once the preflight's `template-pipeline-services` check passes:

```bash
grep -qxF 'ok   [template-pipeline-services]' <(bash upgrade-preflight.sh) &&
  kubectl delete aimtemplatecaches --all --all-namespaces &&
  kubectl delete aimservicetemplates --all --all-namespaces &&
  kubectl delete aimclusterservicetemplates --all
```

`kubectl delete` waits for the finalizers. If a template cache stays in
`Terminating`, check the operator log. v0.2.7 removes the legacy
`aim.eai.amd.com/template-cache-cleanup` finalizer from an AIMService when it
reconciles the service.

If a GitOps tool manages template objects, remove them from the repository
first, or the tool recreates them.

After the upgrade `discovery.createServiceTemplates` has no effect. The models
report it in a `TemplateFieldsIgnored` condition, which doesn't affect
readiness. Keep it as long as you might [roll back](#rollback): v0.2.7 creates
templates for image models without it. Remove it only once you've decided not
to roll back:

```bash
kubectl patch aimmodel <model> -n <namespace> --type json \
  -p '[{"op":"remove","path":"/spec/discovery/createServiceTemplates"}]'
```

### Remove stale v1alpha1 owner references

After the upgrade, the API server no longer serves the v1alpha1 AIMService,
AIMModel and AIMClusterModel, or the template kinds. Garbage collection can't
resolve owner references to them: deleting the owner leaves the dependent
behind, and a foreground delete of the owner, which Argo CD uses by default,
hangs in `foregroundDeletion`.

v0.2.7 rewrites v1alpha1 owner references to AIMService, AIMModel and
AIMClusterModel on the objects it manages when it next reconciles the owner.
Before the upgrade, rewrite the ones left to `aim.eai.amd.com/v1alpha2`. Like
the preflight, the loop only scans the kinds it lists; if your own tools set
such owners on other kinds, add them to it:

```bash
resources="$(kubectl api-resources -o name)"
for resource in inferenceservices.serving.kserve.io httproutes.gateway.networking.k8s.io \
  scaledobjects.keda.sh persistentvolumeclaims jobs.batch configmaps \
  aimartifacts.aim.eai.amd.com aimprofiles.aim.eai.amd.com aimprofilecaches.aim.eai.amd.com \
  aimmodels.aim.eai.amd.com; do
  grep -qxF "${resource}" <<<"${resources}" || continue
  kubectl get "${resource}" --all-namespaces -o json \
    | jq -r '.items[] | . as $item | .metadata.ownerReferences // [] | to_entries[]
        | select(.value.apiVersion == "aim.eai.amd.com/v1alpha1"
          and (.value.kind | IN("AIMService", "AIMModel", "AIMClusterModel")))
        | [$item.metadata.namespace, $item.metadata.name,
          ([{op: "test", path: "/metadata/ownerReferences/\(.key)/uid", value: .value.uid},
            {op: "replace", path: "/metadata/ownerReferences/\(.key)/apiVersion",
              value: "aim.eai.amd.com/v1alpha2"}] | tojson)] | join(" ")' \
    | while read -r namespace name patch; do
        kubectl patch "${resource}" "${name}" -n "${namespace}" --type json -p "${patch}"
      done
done
```

The commands still work after the upgrade, but garbage collection can then
take several minutes to act on a rewritten reference. References to the
v1alpha1 AIMArtifact, AIMRuntimeConfig, AIMClusterRuntimeConfig and
AIMClusterModelSource are fine.

Objects owned by template objects, such as Dedicated template-cache artifacts
and template discovery Jobs, go away when you delete the template objects while
their CRDs exist. Garbage collection can take a minute, so rerun the preflight.
Once the template CRDs are gone, garbage collection no longer deletes such
objects. So before you remove the CRDs, delete each object the preflight still
lists, or remove its owner reference if you need the object:

```bash
kubectl delete <resource> <name> -n <namespace>
kubectl patch <resource> <name> -n <namespace> --type json \
  -p '[{"op":"test","path":"/metadata/ownerReferences/<index>/uid","value":"<uid>"},
    {"op":"remove","path":"/metadata/ownerReferences/<index>"}]'
```

The `test` operation makes the patch fail, instead of removing another owner
reference, when an earlier patch has shifted the index. Rerun the preflight
for fresh commands.

### Update v1alpha1 manifests

AIMService, AIMModel and AIMClusterModel stop serving
`aim.eai.amd.com/v1alpha1` in this release. Existing objects stay readable as
v1alpha2, but applying a v1alpha1 manifest for these kinds fails. Check GitOps
repositories, Helm charts and scripts, and change those manifests to v1alpha2
before you upgrade. Replace template objects in those manifests too:

| v1alpha1 | v1alpha2 |
|---|---|
| `AIMServiceTemplate.spec` | `AIMProfile.spec`, one profile per template profile |
| `AIMClusterServiceTemplate.spec` | `AIMClusterProfile.spec` |
| `AIMTemplateCache` | `AIMProfileCache`, created from `AIMProfile.spec.caching` |
| `AIMService.spec.template` | `AIMService.spec.profile` |
| `AIMService.spec.overrides` | `AIMService.spec.profileOverrides`, see [Profile overlays](../concepts/services.md#profile-overlays) |
| `AIMModel.spec.custom` | `AIMModel.spec.image` (base) and `AIMModel.spec.profiles`, see [Custom Models](../guides/custom-models.md) |
| `AIMModel.spec.customTemplates` | `AIMProfileSet` |
| `AIMModel.spec.profileCopy` | `AIMModel.spec.profiles`, see [Fine-Tuned Models](../guides/fine-tuned-models.md) |
| `AIMModel.spec.modelSources` | `AIMProfile.spec.modelSources` |

AIMArtifact, AIMRuntimeConfig, AIMClusterRuntimeConfig and
AIMClusterModelSource still apply at v1alpha1 in this release. They are
deprecated; switch them to v1alpha2 before the next release. See
[Artifact, runtime config and model source versions](#artifact-runtime-config-and-model-source-versions).

Roll the changed manifests out before you upgrade the CRDs: `helm upgrade` the
release, or sync the GitOps app. Helm, and Flux's helm-controller, look up each
object of the manifest a release last stored by its API version. Once v1alpha1
is no longer served, `helm upgrade` and `helm uninstall` of a release that
stored v1alpha1 AIMService, AIMModel or AIMClusterModel objects fail with
`unable to build kubernetes objects from current release manifest`. To recover
such a release, update the API versions in its stored manifest as in Helm's
[Updating API Versions of a Release Manifest](https://helm.sh/docs/topics/kubernetes_apis/),
with the helm-mapkubeapis plugin and a custom map file, or by editing the
release Secret.

### Remove the template CRDs

This release's CRDs don't include `aimservicetemplates.aim.eai.amd.com`,
`aimclusterservicetemplates.aim.eai.amd.com` and
`aimtemplatecaches.aim.eai.amd.com`. Deleting a CRD deletes every object of
its kind, and the new operator doesn't remove the finalizers of template
objects. So delete the template objects before the upgrade, as in
[Delete template objects](#delete-template-objects); the preflight's
`template-objects` check enforces this.

**Helm**: upgrading the CRDs chart deletes the template CRDs. When the
preflight passes, no template objects are left, so nothing else is needed. If
a GitOps tool syncs the CRDs chart, pause its sync until the preflight passes,
or first annotate the template CRDs as below.

If you can't delete every template object before the upgrade, keep the
template CRDs and remove them by hand after it. This only covers leftover
template objects: every AIMService must still be on the profile pipeline
before the upgrade, and the preflight's `template-pipeline-services` check
still blocks. The new operator ignores `spec.template` and selects an
AIMProfile with the default selector, which can pick a GPU AIMProfile for a CPU
service. Without a free GPU, the rollout stalls, the old pod keeps mounting the
template cache's PVC, and removing the template objects deletes that PVC.

1. Before the upgrade, annotate the template CRDs. Helm doesn't delete a
   resource whose live object has this annotation. The preflight then reports
   template objects as `MANUAL` lines, as in
   [Run the upgrade preflight](#run-the-upgrade-preflight):

   ```bash
   kubectl annotate crd aimservicetemplates.aim.eai.amd.com \
     aimclusterservicetemplates.aim.eai.amd.com aimtemplatecaches.aim.eai.amd.com \
     helm.sh/resource-policy=keep
   ```

2. Upgrade the CRDs and the operator.
3. Remove the template objects and CRDs as for a kubectl install.

**kubectl**: `kubectl apply` doesn't delete CRDs, so the template CRDs stay
after the upgrade. Strip the finalizers from any template objects that are
left, delete the objects while their CRDs still exist, so garbage collection
deletes what they own, then delete the CRDs. The commands first stop, and
change nothing, while a pod mounts the PVC of an AIMArtifact that an
AIMTemplateCache owns:

```bash
(
  set -euo pipefail
  mounted="$({ kubectl get aimartifacts --all-namespaces -o json; kubectl get pods --all-namespaces -o json; } \
    | jq -rs '.[0].items as $artifacts | .[1].items[]
        | select(.status.phase | IN("Succeeded", "Failed") | not) | . as $pod
        | (.spec.volumes[]?.persistentVolumeClaim.claimName // empty) as $claim
        | $artifacts[] | select(.metadata.namespace == $pod.metadata.namespace
          and .status.persistentVolumeClaim == $claim
          and any(.metadata.ownerReferences[]?; .kind == "AIMTemplateCache"))
        | "\($pod.metadata.namespace)/\($pod.metadata.name) mounts PVC \($claim)"')"
  if [[ -n "${mounted}" ]]; then
    printf 'Stopped. These pods mount the PVC of an AIMArtifact that an AIMTemplateCache owns:\n%s\n' \
      "${mounted}" >&2
    exit 1
  fi
  for resource in aimtemplatecaches aimservicetemplates aimclusterservicetemplates; do
    kubectl get "${resource}.aim.eai.amd.com" --all-namespaces \
      -o jsonpath='{range .items[*]}{.metadata.name} {.metadata.namespace}{"\n"}{end}' \
      | while read -r name namespace; do
          kubectl patch "${resource}.aim.eai.amd.com" "${name}" --namespace "${namespace}" \
            --type merge -p '{"metadata":{"finalizers":null}}'
        done
    kubectl delete "${resource}.aim.eai.amd.com" --all --all-namespaces
  done
  kubectl delete crd aimtemplatecaches.aim.eai.amd.com \
    aimservicetemplates.aim.eai.amd.com aimclusterservicetemplates.aim.eai.amd.com
)
```

If they stop, finish moving the services of the listed pods, as in
[Move template services](#move-template-services), and run them again.

Without its finalizer, a template cache deleted this way leaves behind the
AIMArtifacts it hadn't finished downloading. Delete them by hand if no
AIMProfileCache uses them.

### Rollback limits

Until you delete the template objects, you can move each service back to the
template pipeline, as in [Move template services](#move-template-services).
After that, moving back needs new template objects.

After the upgrade, rolling the CRDs and operator back to v0.2.7, as in
[Rollback](#rollback), restores the template pipeline and v1alpha1 serving. It
doesn't restore the template objects or the Dedicated weights you deleted
before the upgrade: recreate the templates from your own manifests if you need
them, and expect Dedicated caches to download again. Do the steps at the start
of [Rollback](#rollback) first; v0.2.7 otherwise moves services back to the
template pipeline, creates templates again and stops reconciling some models.

This release rewrites the owner references of artifact PVCs, adapter
AIMArtifacts and discovered AIMClusterModels to v1alpha2 AIMArtifact and
AIMClusterModelSource. v0.2.7's CRDs don't serve that version, so after the
rollback Kubernetes can't resolve those owners. The children stay, and v0.2.7
logs `no matches for kind "AIMArtifact" in version "aim.eai.amd.com/v1alpha2"`
for events on such a PVC; the error is harmless. Deleting such an AIMArtifact
or AIMClusterModelSource on v0.2.7 leaves its children behind. Upgrading again
removes them, or delete them by hand: the PVCs carry the
`aim.eai.amd.com/cache.name` label, adapters name their parent in
`spec.parentArtifact`, and discovered models carry the
`aim.eai.amd.com/model-source` label.

v0.2.7 doesn't allocate GPUs through DRA. After the rollback, it moves every
AIMService that used DRA back to the device plugin and rolls its pods. On nodes
whose GPUs only the DRA driver publishes, the new pods stay Pending, and the
old DRA pods serve until they restart. v0.2.7 doesn't see DRA nodes either:
for a model that AIM Engine created for a `spec.model.image` service, it finds
no node for the model's profiles and deletes them. The service is then
`Failed` with `ProfileNotFound`, and garbage collection deletes the profiles'
ServingRuntimes, including the `-dra` ones, and their ConfigMaps. Upgrading
again creates the profiles again, and the service serves from its running DRA
pod. To keep such services serving after a rollback, move them to nodes with
the device plugin first.

The `-dra` ServingRuntimes and ConfigMaps of other profiles, and the services'
ResourceClaimTemplates, stay behind. Delete them by hand: the templates carry
the `aim.eai.amd.com/service` label of their service, and the names of the
ServingRuntimes and ConfigMaps end in `-dra-` and a hash.

## Next Steps

- [Installation Reference](installation.md) — Full installation options
- [Changelog](../changelog.md) — Release notes and changes
