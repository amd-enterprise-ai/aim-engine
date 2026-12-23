// MIT License
//
// Copyright (c) 2025 Advanced Micro Devices, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package aimservice

import (
	"context"
	"fmt"
	"time"

	servingv1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	gatewayapiv1 "sigs.k8s.io/gateway-api/apis/v1"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
)

// FetchHPA fetches the KEDA-managed HorizontalPodAutoscaler associated with
// the given InferenceService. Exported for the v1alpha2 profile pipeline, which
// relies on the same naming convention.
func FetchHPA(
	ctx context.Context,
	c client.Client,
	isvc *servingv1beta1.InferenceService,
) controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler] {
	return fetchHPA(ctx, c, isvc)
}

// WithoutDeletedFailedPods drops the pods that failed while being deleted, which
// say nothing about the service's spec. Exported for the v1alpha2
// LLMInferenceService pod health.
func WithoutDeletedFailedPods(
	pods *controllerutils.FetchResult[*corev1.PodList],
) *controllerutils.FetchResult[*corev1.PodList] {
	return withoutDeletedFailedPods(pods)
}

// FetchPredictorPods lists the predictor pods owned by the given
// InferenceService (matched via the KServe inference-service label). Exported
// for the v1alpha2 profile pipeline, which derives scale-to-zero and pod
// health from this pod set.
func FetchPredictorPods(
	ctx context.Context,
	c client.Client,
	isvc *servingv1beta1.InferenceService,
) controllerutils.FetchResult[*corev1.PodList] {
	return controllerutils.FetchList(ctx, c, &corev1.PodList{},
		client.InNamespace(isvc.Namespace),
		client.MatchingLabels{constants.LabelKServeInferenceService: isvc.Name},
	)
}

// HPAComponentHealth returns the HPA component health for an autoscaled
// service, applying the shared scale-to-zero semantics (idle is Ready, the
// activation metric never gates readiness). podCount is the number of observed
// predictor pods and isvcReady reflects the InferenceService Ready condition;
// callers can derive both via FetchPredictorPods and InferenceServiceReady.
func HPAComponentHealth(
	service *aimv1alpha2.AIMService,
	hpa controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler],
	podCount int,
	isvcReady bool,
) controllerutils.ComponentHealth {
	return hpaComponentHealth(service, hpa, podCount, isvcReady)
}

// ClearHPACondition removes the HPAReady condition once the service no longer
// configures autoscaling. Call it from DecorateStatus.
func ClearHPACondition(cm *controllerutils.ConditionManager, service *aimv1alpha2.AIMService) {
	clearHPACondition(cm, service)
}

// SetActivationMetricCondition publishes the informational
// ActivationMetricAvailable condition for a valid scale-from-zero service by
// matching KEDA's exact s0 zero-to-one metric between the expected HPA shape,
// spec, and currentMetrics, or removes it when activation does not apply.
// Reporting only: the condition type omits the component "Ready" suffix so it
// never participates in the Ready rollup and never changes scaling behaviour.
func SetActivationMetricCondition(
	cm *controllerutils.ConditionManager,
	service *aimv1alpha2.AIMService,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
	hpa controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler],
	podCount int,
) {
	setActivationMetricCondition(cm, service, runtimeConfig, hpa, podCount)
}

// ActivationMetricRequeueAfter returns the remaining grace period while the
// scale-from-zero activation metric is awaiting readable HPA evidence. The
// AIMService reconcile requeues with it so the Unknown-to-False deadline is
// enforced even when no watched resource changes.
func ActivationMetricRequeueAfter(
	service *aimv1alpha2.AIMService,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
	hpa controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler],
	podCount int,
	now time.Time,
) time.Duration {
	return activationMetricRequeueAfter(service, runtimeConfig, hpa, podCount, now)
}

// InferenceServicePodsComponentHealth returns the InferenceServicePods
// component health, treating an empty pod list under scale-to-zero as Ready
// (ScaledToZero) rather than a failure. ok is false when there is nothing to
// report (pods were never fetched).
func InferenceServicePodsComponentHealth(
	ctx context.Context,
	clientset kubernetes.Interface,
	service *aimv1alpha2.AIMService,
	hpa controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler],
	pods *controllerutils.FetchResult[*corev1.PodList],
) (controllerutils.ComponentHealth, bool) {
	return inferenceServicePodsHealth(ctx, clientset, service, hpa, pods)
}

// InferenceServiceComponentHealth returns the shared runtime health verdict.
// A current Ready condition is authoritative, while Ready predictor pods prove
// the service is still running during status-generation lag or active scaling.
// While predictorDeployment still runs previous-revision pods, Ready pods keep
// the service running but report RolloutInProgress instead of Ready, or a
// Degraded RolloutStalled once the new revision crash-loops or the Deployment
// exceeds its progress deadline.
func InferenceServiceComponentHealth(
	inferenceService controllerutils.FetchResult[*servingv1beta1.InferenceService],
	inferenceServicePods *controllerutils.FetchResult[*corev1.PodList],
	predictorDeployment controllerutils.FetchResult[*appsv1.Deployment],
) controllerutils.ComponentHealth {
	return inferenceServiceComponentHealth(inferenceService, inferenceServicePods, predictorDeployment)
}

// ServingPodsHealth fills health when ready pods keep a service running while
// KServe does not report the serving resource ready or its Deployment rolls
// out, as for an InferenceService predictor. It reports false when no pod is
// ready. Exported for the v1alpha2 LLMInferenceService health.
func ServingPodsHealth(
	health *controllerutils.ComponentHealth,
	kind, workload string,
	pods *controllerutils.FetchResult[*corev1.PodList],
	deployment controllerutils.FetchResult[*appsv1.Deployment],
	refusalDetail string,
) bool {
	return servingPodsHealth(health, kind, workload, pods, deployment, refusalDetail)
}

// DeploymentRollingOut reports whether some of the Deployment's pods are not
// yet on its current revision.
func DeploymentRollingOut(deployment *appsv1.Deployment) bool {
	return deploymentRollingOut(deployment)
}

// ActivePodCount counts the pods that a ReplicaSet counts as replicas: not
// terminating and not in a terminal phase.
func ActivePodCount(pods *controllerutils.FetchResult[*corev1.PodList]) int {
	return activePodCount(pods)
}

// DeploymentPodCreationFailure returns the refusal message when the
// Deployment's ReplicaFailure condition reports that the API server or an
// admission policy refused a Pod.
func DeploymentPodCreationFailure(deployment *appsv1.Deployment) (string, bool) {
	if deployment == nil {
		return "", false
	}
	for _, cond := range deployment.Status.Conditions {
		if cond.Type == appsv1.DeploymentReplicaFailure && cond.Status == corev1.ConditionTrue &&
			cond.Reason == deploymentReasonFailedCreate {
			return cond.Message, true
		}
	}
	return "", false
}

// InferenceServiceReady reports whether the fetched InferenceService has
// Ready=True. Exported so the profile pipeline can contextualize HPA health.
func InferenceServiceReady(
	isvc controllerutils.FetchResult[*servingv1beta1.InferenceService],
) bool {
	return inferenceServiceReady(isvc)
}

// FetchHTTPRoute fetches the HTTPRoute owned by the AIMService, if routing is
// enabled on the service or its merged runtime config. Exported for reuse by
// the profile-based pipeline.
func FetchHTTPRoute(
	ctx context.Context,
	c client.Client,
	service *aimv1alpha2.AIMService,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
) controllerutils.FetchResult[*gatewayapiv1.HTTPRoute] {
	return fetchHTTPRoute(ctx, c, service, runtimeConfig)
}

// FetchGateway fetches the parent Gateway referenced by the resolved
// gatewayRef when routing is enabled. The listener count drives the
// host-pinning guard. Exported for reuse by the profile-based pipeline.
func FetchGateway(
	ctx context.Context,
	c client.Client,
	service *aimv1alpha2.AIMService,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
) controllerutils.FetchResult[*gatewayapiv1.Gateway] {
	return fetchGateway(ctx, c, service, runtimeConfig)
}

// OpenTelemetryCollectorGVK returns the OpenTelemetry Operator collector kind
// that AIM Engine creates for autoscaled predictors.
func OpenTelemetryCollectorGVK() schema.GroupVersionKind {
	return openTelemetryCollectorGVK
}

// NewOTelCollectorMetadata returns an empty metadata-only collector object
// for watches (with builder.OnlyMetadata), so they share the informer that
// FetchOTelCollector reads from.
func NewOTelCollectorMetadata() *metav1.PartialObjectMetadata {
	return newOTelCollectorMetadata()
}

// DetectOpenTelemetryCollectorAPI reports whether the API server serves the
// opentelemetry.io/v1beta1 OpenTelemetryCollector kind. A missing group
// version is a confident "not installed" (false, nil); any other discovery
// failure is returned.
func DetectOpenTelemetryCollectorAPI(client discovery.DiscoveryInterface) (bool, error) {
	return detectOpenTelemetryCollectorAPI(client)
}

// ManagesPredictorOTelCollector reports whether AIM Engine creates the
// collector of the service's autoscaled InferenceService predictor in place of
// KServe (podMetricsCollector.provider=AIMEngine on the service or its merged
// runtime config).
func ManagesPredictorOTelCollector(service *aimv1alpha2.AIMService, runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon) bool {
	return managesPredictorOTelCollector(service, runtimeConfig)
}

// FetchOTelCollector fetches the metadata of the collector named after the
// Deployment whose pods inject it.
func FetchOTelCollector(
	ctx context.Context,
	c client.Client,
	namespace, name string,
) controllerutils.FetchResult[*metav1.PartialObjectMetadata] {
	return fetchOTelCollector(ctx, c, namespace, name)
}

// PlanOTelCollector plans the collector sidecar of the pods of deploymentName,
// including the handover from a collector KServe created for the
// InferenceService. Pass an empty inferenceService for an LLMInferenceService
// workload.
func PlanOTelCollector(
	planResult *controllerutils.PlanResult,
	service *aimv1alpha2.AIMService,
	deploymentName string,
	inferenceService controllerutils.FetchResult[*servingv1beta1.InferenceService],
	collector controllerutils.FetchResult[*metav1.PartialObjectMetadata],
) {
	planOTelCollector(planResult, service, deploymentName, inferenceService, collector, time.Now())
}

// OTelCollectorPending reports whether the service needs a collector that does
// not exist yet or is still terminating, so a workload that does not exist yet
// must wait for it.
func OTelCollectorPending(
	service *aimv1alpha2.AIMService,
	collector controllerutils.FetchResult[*metav1.PartialObjectMetadata],
) bool {
	return otelCollectorPending(service, collector)
}

// OTelCollectorComponentHealth reports an autoscaled service whose pod metric
// triggers cannot receive data (ConfigValid=False when the
// OpenTelemetryCollector API is not served, Degraded when the collector stays
// terminating, Progressing while a new workload waits for it). Returns a zero
// ComponentHealth otherwise.
func OTelCollectorComponentHealth(
	service *aimv1alpha2.AIMService,
	served bool,
	collector controllerutils.FetchResult[*metav1.PartialObjectMetadata],
	workloadExists bool,
) controllerutils.ComponentHealth {
	return otelCollectorComponentHealth(service, served, collector, workloadExists, time.Now())
}

// ClearRecoveredOTelCollectorCondition removes the OpenTelemetryCollectorReady
// condition once AIM Engine no longer manages the collector or
// OTelCollectorComponentHealth reports nothing, keeping a failed apply until
// the collector exists. Call it from DecorateStatus.
func ClearRecoveredOTelCollectorCondition(
	cm *controllerutils.ConditionManager,
	service *aimv1alpha2.AIMService,
	managed, served bool,
	collector controllerutils.FetchResult[*metav1.PartialObjectMetadata],
	workloadExists bool,
) {
	clearRecoveredOTelCollectorCondition(cm, service, managed, served, collector, workloadExists, time.Now())
}

// SetPodMetricsForwardedCondition publishes (or removes) the informational
// PodMetricsForwarded condition for user metrics that set query without
// metricNames. Call it from DecorateStatus.
func SetPodMetricsForwardedCondition(cm *controllerutils.ConditionManager, service *aimv1alpha2.AIMService) {
	setPodMetricsForwardedCondition(cm, service)
}

// ComputeRuntimeStatus derives replica counts and the formatted Replicas
// string for an AIMService from its HPA (if present) or spec defaults.
//
// MinReplicas override (scale-to-zero):
// Kubernetes' HPA v2 API validates `spec.minReplicas >= 1` unless the
// alpha `HPAScaleToZero` feature gate (KEP-2021, alpha since v1.16) is
// enabled on both the API server and controller manager. KEDA's
// documented contract reflects this: when a ScaledObject has
// `minReplicaCount: 0` KEDA creates the HPA with `Spec.MinReplicas: 1`
// and drives the 0<->1 transition itself outside the HPA (the HPA
// reports `ScalingActive=False / Reason=ScalingDisabled` while the
// target is at 0). Reading status.runtime.MinReplicas straight from the
// HPA therefore lies to the user -- the spec said 0, KEDA happily
// idles to 0, and only the HPA's enforced API floor leaks through.
// We honour `service.Spec.MinReplicas` (the authoritative user intent)
// over `HPA.Spec.MinReplicas` here. When the feature gate eventually
// graduates and KEDA stops pinning HPA min to 1, both values will
// agree and this override becomes a no-op.
func ComputeRuntimeStatus(
	service *aimv1alpha2.AIMService,
	hpa controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler],
) *aimv1alpha1.AIMServiceRuntimeStatus {
	status := &aimv1alpha1.AIMServiceRuntimeStatus{}

	if hpa.OK() && hpa.Value != nil {
		h := hpa.Value
		switch {
		case service.Spec.MinReplicas != nil:
			status.MinReplicas = *service.Spec.MinReplicas
		case h.Spec.MinReplicas != nil:
			status.MinReplicas = *h.Spec.MinReplicas
		}
		status.MaxReplicas = h.Spec.MaxReplicas
		status.CurrentReplicas = h.Status.CurrentReplicas
		// Under scale-to-zero an HPA at the idle floor reports
		// DesiredReplicas=0; surfacing the spec min (also 0) preserves
		// that. The legacy fallback ("DesiredReplicas==0 -> MinReplicas")
		// only matters before the HPA has emitted its first scrape on
		// non-scale-to-zero services, so we keep it gated on min>0.
		switch {
		case h.Status.DesiredReplicas != 0:
			status.DesiredReplicas = h.Status.DesiredReplicas
		case status.MinReplicas == 0:
			status.DesiredReplicas = 0
		default:
			status.DesiredReplicas = status.MinReplicas
		}
	} else {
		var minReplicas int32 = 1
		if service.Spec.MinReplicas != nil {
			minReplicas = *service.Spec.MinReplicas
		} else if service.Spec.Replicas != nil {
			minReplicas = *service.Spec.Replicas
		}

		maxReplicas := minReplicas
		if service.Spec.MaxReplicas != nil {
			maxReplicas = *service.Spec.MaxReplicas
		}

		status.MinReplicas = minReplicas
		status.MaxReplicas = maxReplicas
		status.DesiredReplicas = minReplicas
		if service.Spec.AutoScaling != nil {
			status.CurrentReplicas = 0
		} else {
			status.CurrentReplicas = minReplicas
		}
	}

	if status.MinReplicas == status.MaxReplicas {
		status.Replicas = fmt.Sprintf("%d", status.CurrentReplicas)
	} else {
		status.Replicas = fmt.Sprintf("%d/%d (%d-%d)",
			status.CurrentReplicas, status.DesiredReplicas,
			status.MinReplicas, status.MaxReplicas)
	}

	return status
}

// ConfigureReplicasAndAutoscaling writes the replica count, autoscaling
// annotations, and KEDA metrics onto the InferenceService based on the
// AIMService spec (Replicas → fixed, MinReplicas/MaxReplicas/AutoScaling → KEDA
// autoscaling, unset → single replica). managesCollector keeps the metrics off
// the InferenceService when AIM Engine creates the predictor collector.
func ConfigureReplicasAndAutoscaling(
	isvc *servingv1beta1.InferenceService,
	service *aimv1alpha2.AIMService,
	managesCollector bool,
) {
	configureReplicasAndAutoscaling(isvc, service, managesCollector)
}

// ScaledObjectGVK is the KEDA ScaledObject kind PlanScaledObject returns.
var ScaledObjectGVK = kedaScaledObjectGVK

// PlanScaledObject returns the controller-owned KEDA ScaledObject for the
// predictor Deployment when autoscaling is requested. Exported for the
// v1alpha2 profile pipeline.
func PlanScaledObject(
	ctx context.Context,
	service *aimv1alpha2.AIMService,
	effectiveResources *corev1.ResourceRequirements,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
) client.Object {
	return planScaledObject(ctx, service, effectiveResources, runtimeConfig)
}

// HTTPRouteComponentHealth translates an HTTPRoute fetch result into a
// ComponentHealth entry, taking the routing toggle and gateway configuration
// into account.
func HTTPRouteComponentHealth(
	service *aimv1alpha2.AIMService,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
	httpRoute controllerutils.FetchResult[*gatewayapiv1.HTTPRoute],
) controllerutils.ComponentHealth {
	health := controllerutils.ComponentHealth{
		Component:      "HTTPRoute",
		DependencyType: controllerutils.DependencyTypeDownstream,
	}

	if !isRoutingEnabled(service, runtimeConfig) {
		return controllerutils.ComponentHealth{}
	}

	if resolveGatewayRef(service, runtimeConfig) == nil {
		health.State = constants.AIMStatusFailed
		health.Reason = "GatewayNotConfigured"
		health.Message = "Routing is enabled but no gatewayRef is configured in service or runtime config"
		health.Errors = []error{
			controllerutils.NewInvalidSpecError(
				"GatewayNotConfigured",
				"Routing is enabled but no gatewayRef is configured. Set spec.routing.gatewayRef on the service or runtimeConfig.routing.gatewayRef on the runtime config.",
				nil,
			),
		}
		return health
	}

	if httpRoute.Error != nil {
		if httpRoute.IsNotFound() {
			health.State = constants.AIMStatusProgressing
			health.Reason = "HTTPRouteCreating"
			health.Message = "HTTPRoute is being created"
			return health
		}
		health.State = constants.AIMStatusFailed
		health.Reason = "HTTPRouteFetchError"
		health.Message = httpRoute.Error.Error()
		health.Errors = []error{httpRoute.Error}
		return health
	}

	return httpRoute.ToComponentHealth("HTTPRoute", controllerutils.GetHTTPRouteHealth)
}

// ComponentRouteConfig is the ComponentHealth name (and condition-type stem,
// RouteConfigReady) for the routing host-pinning prerequisite check. Exported
// so the profile pipeline and its tests reference one source of truth.
const ComponentRouteConfig = "RouteConfig"

// ReasonRouteHostnameRequired is the failure reason surfaced when routing is
// enabled on a multi-listener gateway without any hostnames configured.
const ReasonRouteHostnameRequired = "RouteHostnameRequired"

// RoutingHostnameComponentHealth enforces the host-pinning guard: when routing
// is enabled, a gatewayRef resolves, and the parent gateway exposes more than
// one listener, the route must be pinned to a hostname. Without one, the
// generated HTTPRoute would attach to every listener on the gateway and could
// be reached on listeners that do not enforce the intended authentication
// (the EAI-6951 auth bypass). In that case the route is intentionally not
// created (see PlanHTTPRoute) and this surfaces ConfigValid=False so the user
// knows why.
//
// The guard only fires when the gateway was successfully fetched (so the
// listener count is known); a single-listener gateway, a configured hostname,
// or an unfetched gateway returns an empty (non-blocking) health entry.
func RoutingHostnameComponentHealth(
	service *aimv1alpha2.AIMService,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
	gateway controllerutils.FetchResult[*gatewayapiv1.Gateway],
) controllerutils.ComponentHealth {
	if !isRoutingEnabled(service, runtimeConfig) {
		return controllerutils.ComponentHealth{}
	}
	if resolveGatewayRef(service, runtimeConfig) == nil {
		return controllerutils.ComponentHealth{}
	}
	if !gateway.OK() || !requiresHostname(gateway.Value) {
		return controllerutils.ComponentHealth{}
	}
	if len(resolveHostnames(service, runtimeConfig)) > 0 {
		return controllerutils.ComponentHealth{}
	}

	return controllerutils.ComponentHealth{
		Component:      ComponentRouteConfig,
		DependencyType: controllerutils.DependencyTypeDownstream,
		State:          constants.AIMStatusFailed,
		Reason:         ReasonRouteHostnameRequired,
		Message:        "Parent gateway has multiple listeners but no routing hostnames are configured; refusing to create an all-hosts route",
		Errors: []error{
			controllerutils.NewInvalidSpecError(
				ReasonRouteHostnameRequired,
				"The parent gateway exposes more than one listener, so the route must be pinned to a hostname to avoid attaching to listeners that do not enforce authentication. Set spec.routing.hostnames on the service or runtimeConfig.routing.hostnames on the runtime config.",
				nil,
			),
		},
	}
}

// ComponentScaleToZeroConfig is the ComponentHealth name (and condition-type
// stem, ScaleToZeroConfigReady) for the scale-from-zero routing-prerequisite
// check. Exported so the profile pipeline and its tests reference one source
// of truth.
const ComponentScaleToZeroConfig = "ScaleToZeroConfig"

// ComponentAutoscalingConfig is the ComponentHealth name (and condition-type
// stem, AutoscalingConfigReady) for the autoscaling-trigger prerequisite
// check. Exported so the profile pipeline and its tests reference one source
// of truth.
const ComponentAutoscalingConfig = "AutoscalingConfig"

// AutoscalingTriggerComponentHealth enforces the invariant that whenever the
// controller stamps autoscalerClass=external (i.e. autoscaling is configured
// via minReplicas/maxReplicas/autoScaling) a KEDA ScaledObject with at least
// one trigger is also authored. planScaledObject only emits a ScaledObject
// when a trigger resolves -- the scale-from-zero gateway activation trigger
// (minReplicas=0) or a user-defined autoScaling.metrics entry. Configuring
// autoscaling with neither leaves the predictor under external scaling control
// with nothing to drive it: the declared replica bounds are never enforced and
// the service strands (e.g. maxReplicas set but the deployment never scales).
// That combination is surfaced as ConfigValid=False (blocking apply) instead
// of silently mis-scaling.
//
// Returns a zero ComponentHealth (Component == "") when the configuration is
// valid.
func AutoscalingTriggerComponentHealth(
	service *aimv1alpha2.AIMService,
) controllerutils.ComponentHealth {
	hasAutoscaling := service.Spec.AutoScaling != nil ||
		service.Spec.MinReplicas != nil ||
		service.Spec.MaxReplicas != nil
	if !hasAutoscaling {
		return controllerutils.ComponentHealth{}
	}
	// Scale-from-zero always contributes the gateway activation trigger, and a
	// user metric contributes its own; either makes the ScaledObject valid.
	if isScaleToZero(service) || len(collectUserMetrics(service)) > 0 {
		return controllerutils.ComponentHealth{}
	}

	message := "Autoscaling is configured (minReplicas/maxReplicas/autoScaling) but no scaling " +
		"trigger resolves, so no KEDA ScaledObject is created and the declared replica bounds are " +
		"never enforced. Add a scaling metric (spec.autoScaling.metrics, e.g. a vLLM PodMetric), set " +
		"minReplicas=0 to enable scale-from-zero, or use spec.replicas for a fixed replica count."

	return controllerutils.ComponentHealth{
		Component:      ComponentAutoscalingConfig,
		State:          constants.AIMStatusFailed,
		Reason:         aimv1alpha1.AIMServiceReasonAutoscalingRequiresMetrics,
		Message:        message,
		DependencyType: controllerutils.DependencyTypeUpstream,
		Errors: []error{
			controllerutils.NewInvalidSpecError(
				aimv1alpha1.AIMServiceReasonAutoscalingRequiresMetrics,
				message,
				nil,
			),
		},
	}
}

// ScaleToZeroRoutingComponentHealth validates the scale-from-zero prerequisite
// that routing be enabled. The 0->1 activation trigger reads a gateway metric
// associated with the service's HTTPRoute. With routing disabled a
// minReplicas=0 service idles to zero and can never wake, so the combination is
// surfaced as ConfigValid=False (blocking apply) instead of silently sleeping
// forever.
//
// Returns a zero ComponentHealth (Component == "") when the configuration is
// valid, so callers can skip appending it.
func ScaleToZeroRoutingComponentHealth(
	service *aimv1alpha2.AIMService,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
) controllerutils.ComponentHealth {
	if !isScaleToZero(service) || isRoutingEnabled(service, runtimeConfig) {
		return controllerutils.ComponentHealth{}
	}

	message := "Scale-from-zero (minReplicas=0) requires routing to be enabled: " +
		"the 0->1 activation trigger queries gateway-side metrics that only " +
		"exist once an HTTPRoute is wired up, so with routing disabled the service " +
		"can never wake from zero. Enable routing (spec.routing.enabled or " +
		"runtimeConfig.routing.enabled) or set minReplicas>=1."

	return controllerutils.ComponentHealth{
		Component:      ComponentScaleToZeroConfig,
		State:          constants.AIMStatusFailed,
		Reason:         aimv1alpha1.AIMServiceReasonRoutingRequired,
		Message:        message,
		DependencyType: controllerutils.DependencyTypeUpstream,
		Errors: []error{
			controllerutils.NewInvalidSpecError(
				aimv1alpha1.AIMServiceReasonRoutingRequired,
				message,
				nil,
			),
		},
	}
}

// ScaleToZeroActivationMetricComponentHealth validates that the activation
// metric query can be resolved from the service override, merged RuntimeConfig,
// or selected built-in provider. It is silent when scale-to-zero does not
// apply, when routing validation should take precedence, or when the query is
// valid.
func ScaleToZeroActivationMetricComponentHealth(
	service *aimv1alpha2.AIMService,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
) controllerutils.ComponentHealth {
	if !isScaleToZero(service) || !isRoutingEnabled(service, runtimeConfig) {
		return controllerutils.ComponentHealth{}
	}

	_, err := validateScaleToZeroActivationMetric(service, runtimeConfig)
	if err == nil {
		return controllerutils.ComponentHealth{}
	}

	message := fmt.Sprintf(
		"Scale-from-zero activation metric query is invalid: %v. "+
			"Select a built-in gateway provider, or select custom and set "+
			"spec.scaleFromZero.activationMetricQueryTemplate on the AIMService "+
			"or its RuntimeConfig.",
		err,
	)
	return controllerutils.ComponentHealth{
		Component:      ComponentScaleToZeroConfig,
		State:          constants.AIMStatusFailed,
		Reason:         aimv1alpha1.AIMServiceReasonActivationMetricQueryInvalid,
		Message:        message,
		DependencyType: controllerutils.DependencyTypeUpstream,
		Errors: []error{
			controllerutils.NewInvalidSpecError(
				aimv1alpha1.AIMServiceReasonActivationMetricQueryInvalid,
				message,
				err,
			),
		},
	}
}

// PlanScaledObjectForDeployment plans the controller-owned KEDA ScaledObject
// for an explicit serving Deployment rather than the InferenceService
// predictor. backendServiceName is the Service the HTTPRoute forwards to,
// which the kgateway activation metric is labeled by. The profile pipeline
// uses it for LLMInferenceService workloads.
func PlanScaledObjectForDeployment(
	ctx context.Context,
	service *aimv1alpha2.AIMService,
	effectiveResources *corev1.ResourceRequirements,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
	deploymentName string,
	backendServiceName string,
) client.Object {
	return planScaledObjectForDeployment(ctx, service, effectiveResources, runtimeConfig, deploymentName, backendServiceName)
}

// FetchHPAForDeployment fetches the HorizontalPodAutoscaler KEDA creates for a
// ScaledObject targeting deploymentName (keda-hpa-<deployment>).
func FetchHPAForDeployment(
	ctx context.Context,
	c client.Client,
	namespace, deploymentName string,
) controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler] {
	return controllerutils.Fetch(ctx, c, client.ObjectKey{
		Namespace: namespace,
		Name:      "keda-hpa-" + deploymentName,
	}, &autoscalingv2.HorizontalPodAutoscaler{})
}

// ScaledToZero reports whether a scale-to-zero service is currently idle at
// zero replicas, using the same HPA evidence as the InferenceService pod
// health verdict.
func ScaledToZero(
	service *aimv1alpha2.AIMService,
	hpa controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler],
	podCount int,
) bool {
	return scaledToZeroNow(service, hpa, podCount)
}
