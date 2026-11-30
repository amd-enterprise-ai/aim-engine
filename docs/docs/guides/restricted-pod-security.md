# Restricted Pod Security

A namespace that enforces the Pod Security Standard `restricted` refuses inference pods without a security context. AIM images run as root by default, so the Pod must also select a non-root user. This guide shows the settings that let inference pods run in such a namespace.

To make a namespace enforce `restricted`, label it:

```bash
kubectl label namespace my-models pod-security.kubernetes.io/enforce=restricted
```

Pod Security admission checks a Pod only when the Pod is created. Pods that already run in the namespace continue to run.

Two fields set the security contexts of the inference pods: `spec.podSecurityContext` for the Pod and `spec.securityContext` for the inference container. [Security contexts](../concepts/runtime-config.md#security-contexts) describes the two fields, their precedence and the values that AIM Engine refuses. For the security limits of the roles that write these fields, see the [warning in Team RBAC](../admin/security.md#team-rbac-security-contexts).

## Security Contexts

Set `spec.podSecurityContext` and `spec.securityContext`, for example in the runtime config `default` of the namespace. AIM Engine uses the runtime config `default` for each service in the namespace that does not set `runtimeConfigName`:

```yaml
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMRuntimeConfig
metadata:
  name: default
  namespace: my-models
spec:
  podSecurityContext:
    runAsNonRoot: true
    runAsUser: 1000
    runAsGroup: 1000
    fsGroup: 1000
    supplementalGroups: [44, 110]   # host GIDs of video and render; see GPU Device Groups
    seccompProfile:
      type: RuntimeDefault
  securityContext:
    allowPrivilegeEscalation: false
    capabilities:
      drop: [ALL]
  podMetricsCollector:
    provider: AIMEngine   # only for autoscaled services; see Autoscaling Sidecar
```

## HOME and USER

AIM images have no user entry for a non-root UID, so the inference container also needs `HOME` set to a writable directory and `USER` set to a name. Without `HOME`, vLLM tries to write its cache below `/`, and the container stops with `Permission denied: '/.cache'`. Without `USER`, PyTorch cannot find a user name for the UID, and the container stops with `getpwuid(): uid not found`.

Set the two variables in the runtime config `spec.env`, next to the two security fields. The runtime config `spec.env` reaches the inference container of every AIMService that uses the runtime config, with or without `spec.profile`:

```yaml
spec:
  env:
    - name: HOME
      value: /tmp
    - name: USER
      value: aim
```

A value for the same name in the AIMService `spec.env` or the AIMProfile `containerEnv` wins over the runtime config value; see [Inference container env](../concepts/runtime-config.md#inference-container-env). To set the variables for one service only, use its `spec.env`. Unlike `spec.profileOverrides.containerEnv`, it doesn't create an overlay profile, so the model weights don't download again.

## AITER Kernels

The AIM runtime installs pre-built AITER kernels into the AITER package directory of the image, which belongs to root. Use an AIM image whose runtime links the kernels into a private `AITER_JIT_DIR` when that directory is read-only; at startup, such a runtime logs `Using AITER_JIT_DIR=...`. With an older image, for example `docker.io/amdenterpriseai/aim-meta-llama-llama-3-1-8b-instruct:0.11.1`, the runtime logs `Permission denied` warnings for the kernels, the server becomes ready, and the engine stops at the first inference request with `ModuleNotFoundError`.

## GPU Device Groups

GPU device access needs `supplementalGroups`. The AMD GPU device plugin gives the container `/dev/kfd` and `/dev/dri/renderD*` with the host group of `render` and mode 0660, and `/dev/dri/card*` with the host group of `video`. `fsGroup` does not change device files. If the Pod does not have these host GIDs in `supplementalGroups`, the GPU runtime cannot open the devices and reports that no GPU is available. The GIDs depend on the operating system of the node. To find them, run this command on a GPU node:

```bash
stat -c '%g %n' /dev/kfd /dev/dri/card* /dev/dri/renderD*
```

The values 44 (`video`) and 110 (`render`) in the example are from one Ubuntu node. They are not defaults.

## CA Init Container

If the runtime config sets `additionalCABundleRef`, the inference pods also get a CA init container. It runs as UID 1000 without privilege escalation and drops all capabilities, and the Pod `seccompProfile` applies to it.

## LLMInferenceService-Served Services

A service with `servingAPI: LLMInferenceService` uses the same settings. AIM Engine sets the security contexts and the runtime config `spec.env` on its `LLMInferenceService`, and they reach the `main` container.

KServe's base template already sets `allowPrivilegeEscalation: false`, drops all capabilities and sets the `RuntimeDefault` seccomp profile on `main`. The profile's projected `LLMInferenceServiceConfig` sets `runAsNonRoot: false` on `main`, because AIM images run as root by default. When `podSecurityContext` sets `runAsNonRoot` and `securityContext` doesn't, AIM Engine repeats the Pod value on `main`, so the runtime config above works unchanged.

KServe merges the security contexts field by field over its base template and the projected config. A value therefore replaces only the fields it sets: `securityContext: {}` keeps the values of the base template.

If Pod Security admission refuses the workload Pod, the service is `Failed`, and its `LLMInferenceServiceReady` condition has the reason `PodCreationFailed` and the refusal text.

## Autoscaling Sidecar

A service that [autoscales](scaling-and-autoscaling.md#autoscaling-with-keda) on `spec.autoScaling.metrics` gets an OpenTelemetry collector sidecar container, `otc-container`, in each inference Pod. By default KServe configures this sidecar for InferenceService-served services, without a security context, so Pod Security admission refuses the Pod. To run these services in a namespace that enforces `restricted`, set [`podMetricsCollector.provider: AIMEngine`](../concepts/runtime-config.md#pod-metrics-collector) in the runtime config of the namespace, as in the example above, and install the OpenTelemetry Operator. AIM Engine then creates the collector, as it always does for LLMInferenceService-served services, and the sidecar runs without privilege escalation and drops all capabilities. See [Metrics collector for autoscaled services](../admin/upgrading.md#metrics-collector-for-autoscaled-services) for what changes when you set the provider for running services.

`spec.securityContext` does not apply to the sidecar; it gets `runAsNonRoot`, the user and the seccomp profile from `spec.podSecurityContext`. Set these fields in `spec.podSecurityContext`, as in the example above, and not only in `spec.securityContext`. Otherwise Pod Security admission refuses the Pod because of the sidecar.

## Limitations

Without `podMetricsCollector.provider: AIMEngine`, autoscaled InferenceService-served services cannot run in a namespace that enforces `restricted`; see [Autoscaling Sidecar](#autoscaling-sidecar).

With the provider set, the `aim-template-migration` tool of v0.2.7 can move an autoscaled service to a profile and keep its InferenceService, so that the model does not restart (see [Move template services](../admin/upgrading.md#move-template-services)). Until the next change to the spec of such a service, KServe keeps the collector of that InferenceService, and the sidecar of a new inference Pod has no security context. In a namespace that enforces `restricted`, Pod Security admission refuses such a Pod, for example when the service scales out. After the next change to the spec of the service, AIM Engine replaces the collector.

## Troubleshooting

If Pod Security admission refuses the inference Pod, the service status is `Failed`, and the conditions `InferenceServiceReady` and `Ready` have the reason `PodCreationFailed`. While an older inference Pod still serves, the service stays `Running`, and only the `InferenceServiceReady` message has the refusal text. To see the text:

```bash
kubectl get aimservice <name> -n my-models \
  -o jsonpath='{.status.conditions[?(@.type=="InferenceServiceReady")].message}'
```

A message such as `violates PodSecurity "restricted:latest": runAsNonRoot != true` names the missing field and the container. A frequent cause is an AIMService that sets its own `podSecurityContext` or `securityContext`: this value replaces the runtime config value as a whole, also when it is `{}`. If the message names the container `otc-container`, the reason tells which part is missing:

- `runAsNonRoot != true` or `seccompProfile`: `spec.podSecurityContext` does not set the field, and the sidecar has no value of its own. See [Autoscaling Sidecar](#autoscaling-sidecar).
- `allowPrivilegeEscalation != false` or `unrestricted capabilities`: KServe configured the sidecar, which has no container security context. See [Autoscaling Sidecar](#autoscaling-sidecar) and [Limitations](#limitations).

The ReplicaSet tries again to create the Pod, with an increasing delay of up to about 16 minutes. To try again at once after you fix the cause, restart the predictor Deployment:

```bash
kubectl rollout restart deployment/<isvc-name>-predictor -n my-models
```

To find `<isvc-name>`, run `kubectl get inferenceservice -n my-models -l aim.eai.amd.com/service.name=<name>`.
