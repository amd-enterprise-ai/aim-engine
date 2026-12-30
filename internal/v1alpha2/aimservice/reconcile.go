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
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	kservev1alpha1 "github.com/kserve/kserve/pkg/apis/serving/v1alpha1"
	kservev1alpha2 "github.com/kserve/kserve/pkg/apis/serving/v1alpha2"
	servingv1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"
	gatewayapiv1 "sigs.k8s.io/gateway-api/apis/v1"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/aimadapter"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/trust"
	"github.com/amd-enterprise-ai/aim-engine/internal/utils"
	aimruntimeconfig "github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimruntimeconfig"
	v1alpha1service "github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimservice"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimprofile"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/profilecache"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/runtimeprojection"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/serving"
)

const (
	reasonFetchError               = "FetchError"
	reasonProfileRuntimeConverging = "ProfileRuntimeConverging"
	serviceControllerNameLabel     = constants.AimLabelDomain + "/service.name"
)

// ProfileServiceReconciler implements the domain logic for profile-based
// AIMService reconciliation. It works on the v1alpha2 AIMService, whose spec
// and status are the shared v1alpha1 AIMServiceSpec and AIMServiceStatus types.
type ProfileServiceReconciler struct {
	Scheme    *runtime.Scheme
	Recorder  record.EventRecorder
	APIReader client.Reader

	// LLMInferenceService enables serving services with
	// spec.servingAPI=LLMInferenceService through a KServe LLMInferenceService.
	LLMInferenceService serving.LLMInferenceServiceSupport

	// OpenTelemetryCollectorServed reports whether the cluster serves the
	// OpenTelemetryCollector API, detected once at startup.
	OpenTelemetryCollectorServed bool

	// DRAAPIServed reports whether the cluster serves resource.k8s.io/v1. Node
	// matching lists the DRA devices only when it does.
	DRAAPIServed bool

	// ServedModelLister lists the models each ready serving replica serves,
	// which promotes staged adapters to Loaded. Without it the served models
	// are not fetched and adapters report their staged state only.
	ServedModelLister aimadapter.ServedModelLister

	recentServedModels aimadapter.RecentServedModels
}

// GetApplyOptions returns apply options derived from the merged
// AIMRuntimeConfig so label propagation rules are honoured on child resources
// (InferenceService, HTTPRoute, ConfigMap, AIMProfileCache).
func (r *ProfileServiceReconciler) GetApplyOptions(obs ServiceObservation) controllerutils.ApplyOptions {
	return aimruntimeconfig.GetApplyOptions(obs.mergedRuntimeConfig.Value)
}

// ServiceFetchResult holds all resources fetched for a profile-based
// AIMService reconcile.
type ServiceFetchResult struct {
	service *aimv1alpha2.AIMService

	// servingAPI is the KServe API the service resolves to. servesLLM is true
	// when that API is LLMInferenceService and the operator supports it; only
	// then are the LLMInferenceService resources fetched, and the
	// InferenceService ones are not.
	servingAPI aimv1alpha1.AIMServingAPI
	servesLLM  bool

	llmInferenceService     controllerutils.FetchResult[*kservev1alpha2.LLMInferenceService]
	llmInferenceServicePods *controllerutils.FetchResult[*corev1.PodList]
	// llmWorkloadDeployment is the LLMInferenceService workload Deployment. It
	// reports a rollout and a refused Pod: KServe reports the
	// LLMInferenceService Ready while old pods serve, and does not copy the
	// Deployment's ReplicaFailure condition.
	llmWorkloadDeployment controllerutils.FetchResult[*appsv1.Deployment]
	// profileLLMConfig is the namespaced LLMInferenceServiceConfig the
	// LLMInferenceService references. Like profileRuntime, it must be current
	// before the LLMInferenceService is created so KServe never renders a pod
	// from the bare system-namespace config.
	profileLLMConfig controllerutils.FetchResult[*kservev1alpha2.LLMInferenceServiceConfig]
	// llmBaseRefs are the user-supplied spec.llmInferenceService.baseRefs as
	// resolved in the service namespace or kserveNamespace.
	llmBaseRefs  []llmBaseRef
	kserveConfig controllerutils.FetchResult[*corev1.ConfigMap]
	// staleAutoscaling holds the autoscaling objects to delete once the
	// service no longer autoscales; see fetchStaleAutoscaling.
	staleAutoscaling []controllerutils.FetchResult[*unstructured.Unstructured]
	kserveNamespace  string

	profile        controllerutils.FetchResult[*aimv1alpha2.AIMProfile]
	clusterProfile controllerutils.FetchResult[*aimv1alpha2.AIMClusterProfile]
	overlayProfile controllerutils.FetchResult[*aimv1alpha2.AIMProfile]

	// resolution carries the outcome of the multi-mode resolver: which
	// shape was used, the candidates considered (for ambiguity reporting),
	// and any non-fatal note (e.g. "selector matched 3 profiles; picked
	// alphabetical winner") to surface through getProfileHealth.
	resolution profileResolution

	// profileCache follows the service's requested cache mode and is used for
	// service-level cache readiness. runtimeProfileCache is always the Ready
	// Shared cache selected by runtime producers, including for Dedicated
	// services, so freshness checks rebuild the same projection content.
	profileCache        controllerutils.FetchResult[*aimv1alpha2.AIMProfileCache]
	runtimeProfileCache controllerutils.FetchResult[*aimv1alpha2.AIMProfileCache]

	inferenceService     controllerutils.FetchResult[*servingv1beta1.InferenceService]
	inferenceServicePods *controllerutils.FetchResult[*corev1.PodList]
	predictorDeployment  controllerutils.FetchResult[*appsv1.Deployment]
	hpa                  controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler]
	httpRoute            controllerutils.FetchResult[*gatewayapiv1.HTTPRoute]
	gateway              controllerutils.FetchResult[*gatewayapiv1.Gateway]

	// otelCollector is the metrics collector sidecar config of the serving
	// workload, named otelCollectorName. It is fetched only when AIM Engine
	// manages it (managesOTelCollector: always for an LLMInferenceService,
	// and for an InferenceService with podMetricsCollector.provider=AIMEngine)
	// and the cluster serves the OpenTelemetryCollector API.
	otelCollectorServed  bool
	managesOTelCollector bool
	otelCollectorName    string
	otelCollector        controllerutils.FetchResult[*metav1.PartialObjectMetadata]

	// legacyProfileConfigMap is the legacy inline-predictor service-owned profile
	// ConfigMap (<service>-profile-<hash>), fetched so PlanResources can
	// garbage-collect it after the observed InferenceService has safely
	// transitioned away from it. Absent (IsNotFound) for services created after
	// the ServingRuntime-reference rewrite, in which case cleanup is a no-op.
	legacyProfileConfigMap controllerutils.FetchResult[*corev1.ConfigMap]

	// serviceProfileCaches and serviceOverlayProfiles carry this service's
	// controller label, so PlanResources can delete those of a previous AIMProfile.
	serviceProfileCaches   controllerutils.FetchResult[*aimv1alpha2.AIMProfileCacheList]
	serviceOverlayProfiles controllerutils.FetchResult[*aimv1alpha2.AIMProfileList]

	// profileRuntime and profileRuntimeConfigMap must both exist before a new
	// InferenceService references a cluster profile's bare ClusterServingRuntime.
	// Without this precondition, KServe can render the first predictor revision
	// from the bare ClusterServingRuntime before the lazy ServingRuntime
	// projection controller has
	// materialised the profile volume.
	// ComposeState replaces them with draRuntime, the DRA variant fetched for
	// GPU profiles served as an InferenceService, when the service uses DRA.
	profileRuntime          controllerutils.FetchResult[*kservev1alpha1.ServingRuntime]
	profileRuntimeConfigMap controllerutils.FetchResult[*corev1.ConfigMap]
	draRuntime              fetchedProfileRuntime

	// claimTemplates are the ResourceClaimTemplates the service owns, fetched
	// for GPU profiles so templates of earlier device requests can be removed.
	claimTemplates controllerutils.FetchResult[[]resourcev1.ResourceClaimTemplate]

	mergedRuntimeConfig controllerutils.FetchResult[*aimv1alpha1.AIMRuntimeConfigCommon]
	additionalCABundle  controllerutils.FetchResult[*corev1.ConfigMap]

	// resourceMatchNodes are fetched only when spec.resources overrides an
	// accelerator-backed profile. They let the service evaluate its effective
	// footprint independently of the base profile's default-resource readiness.
	resourceMatchNodes   aimprofile.NodeInventory
	resourceMatchNodeErr error

	// adapterDeps holds the per-adapter artifacts, staging Jobs, and resolved
	// base-model artifact for spec.adapters. Populated only when the service
	// declares adapters. See internal/aimadapter.
	adapterDeps  aimadapter.Dependencies
	servedModels aimadapter.ServedModelObservation
}

// servingPods returns the pods of the workload that serves the service: the
// LLMInferenceService workload pods or the InferenceService predictor pods. A
// serving workload confirmed absent has no pods; nil means the pods are
// unknown this cycle.
func (f *ServiceFetchResult) servingPods() *controllerutils.FetchResult[*corev1.PodList] {
	pods, workloadAbsent := f.inferenceServicePods, f.inferenceService.IsNotFound()
	if f.servesLLM {
		pods, workloadAbsent = f.llmInferenceServicePods, f.llmInferenceService.IsNotFound()
	}
	if pods == nil && workloadAbsent {
		return &controllerutils.FetchResult[*corev1.PodList]{Value: &corev1.PodList{}}
	}
	return pods
}

// ServiceObservation holds state derived from the fetch result plus any
// artefacts computed once in ComposeState for reuse during planning and
// status decoration.
type ServiceObservation struct {
	ServiceFetchResult

	resolvedProfileSpec   *aimv1alpha2.AIMProfileSpecCommon
	resolvedProfileStatus *aimv1alpha2.AIMProfileStatus
	profileName           string
	profileScope          aimv1alpha1.AIMResolutionScope

	// desiredOverlayProfile, when non-nil, is a service-owned AIMProfile
	// materialised from the resolved seed profile with
	// service.Spec.ProfileOverrides applied. It is the AIMProfile every
	// downstream resource (cache, ConfigMap, InferenceService) is keyed
	// against — profileName/profileScope/resolvedProfileSpec all already
	// point at it once the overlay path is taken in ComposeState.
	desiredOverlayProfile *aimv1alpha2.AIMProfile

	hasModelSources   bool
	profileCacheReady bool

	// allocation is how the inference pods request GPUs.
	allocation allocationDecision
	// profileRuntimeName is the namespaced ServingRuntime the InferenceService
	// references when it is not the profile's own: its DRA variant.
	profileRuntimeName string

	// effectiveResources is the profile's resolved resource block with
	// AIMService.spec.resources merged on top. serviceResourceMatch evaluates
	// that exact footprint against nodes, allowing a smaller service override
	// to rescue a base profile whose generated defaults do not fit.
	effectiveResources            *corev1.ResourceRequirements
	serviceResourceMatch          aimprofile.NodeMatchResult
	serviceResourceMatchEvaluated bool

	// Pre-computed names and profile artefacts, produced once in ComposeState
	// so the InferenceService name and the profile YAML filename wired into the
	// AIM model-serving process environment cannot drift between planning and
	// status decoration. On failure these stay empty and configErr is set, which
	// getConfigHealth surfaces as an InvalidSpec condition on the AIMService.
	isvcName         string
	profileYAMLName  string
	profileAssembled bool

	// desiredProfileRuntime and desiredProfileRuntimeConfigMap represent the
	// current profile/cache projection. Their shared content hash gates
	// InferenceService reconciliation until both observed siblings match.
	// PlanResources applies missing resources, while the projection controller
	// converges stale existing resources under its own field manager.
	desiredProfileRuntime          *kservev1alpha1.ServingRuntime
	desiredProfileRuntimeConfigMap *corev1.ConfigMap
	// desiredProfileLLMConfig is the namespaced LLMInferenceServiceConfig
	// projection, set only when the service is served as an LLMInferenceService.
	desiredProfileLLMConfig *kservev1alpha2.LLMInferenceServiceConfig

	// servingAPIErr rejects a service whose serving API cannot be honoured.
	servingAPIErr error

	// desiredClaimTemplate is the ResourceClaimTemplate a DRA service's pods
	// claim their GPUs from; nil for other services.
	desiredClaimTemplate *resourcev1.ResourceClaimTemplate

	// configErr records failures encountered while deriving profile-dependent
	// artefacts (e.g. ISVC name generation, profile YAML assembly). It is
	// surfaced through the component health pipeline so the user sees a
	// ConfigValid=False condition instead of a silently stalled reconcile.
	configErr error

	// runtimeStatus captures replica counts (from HPA or spec defaults) that
	// feed the AIMService Replicas printcolumn.
	runtimeStatus *aimv1alpha1.AIMServiceRuntimeStatus

	// adapterState is the computed adapter staging state (spec.adapters),
	// produced in ComposeState by the shared internal/aimadapter engine.
	adapterState aimadapter.State
}

// GetComponentHealth returns health entries for each component the service
// depends on or owns.
func (obs ServiceObservation) GetComponentHealth(ctx context.Context, clientset kubernetes.Interface) []controllerutils.ComponentHealth {
	var health []controllerutils.ComponentHealth

	if cfg := obs.getConfigHealth(); cfg.Component != "" {
		health = append(health, cfg)
	}
	if cfg := servingAPIComponentHealth(obs.servingAPI, obs.servingAPIErr); cfg.Component != "" {
		health = append(health, cfg)
	}
	if cfg := llmBaseRefsComponentHealth(obs.llmBaseRefs, obs.kserveNamespace, obs.service.Namespace); cfg.Component != "" {
		health = append(health, cfg)
	}
	if cfg := llmAutoscalingComponentHealth(obs.service, obs.ServiceFetchResult); cfg.Component != "" {
		health = append(health, cfg)
	}

	// Scale-from-zero requires routing; surface the invalid combination as
	// ConfigValid=False.
	if cfg := v1alpha1service.ScaleToZeroRoutingComponentHealth(obs.service, obs.mergedRuntimeConfig.Value); cfg.Component != "" {
		health = append(health, cfg)
	}
	if cfg := v1alpha1service.ScaleToZeroActivationMetricComponentHealth(
		obs.service,
		obs.mergedRuntimeConfig.Value,
	); cfg.Component != "" {
		health = append(health, cfg)
	}

	// Routing on a multi-listener gateway requires a hostname pin; otherwise
	// the route attaches to every listener and can bypass authentication.
	// Surface as ConfigValid=False even before a profile resolves (the route
	// is also not created).
	if cfg := v1alpha1service.RoutingHostnameComponentHealth(obs.service, obs.mergedRuntimeConfig.Value, obs.gateway); cfg.Component != "" {
		health = append(health, cfg)
	}

	// Autoscaling configured but no trigger resolves -> ConfigValid=False, so
	// the invariant (external autoscaler class implies a ScaledObject) holds.
	if cfg := v1alpha1service.AutoscalingTriggerComponentHealth(obs.service); cfg.Component != "" {
		health = append(health, cfg)
	}

	// Pod metric triggers need the collector sidecar to receive data.
	if obs.managesOTelCollector {
		if cfg := v1alpha1service.OTelCollectorComponentHealth(
			obs.service,
			obs.otelCollectorServed,
			obs.otelCollector,
			obs.workloadExists(),
		); cfg.Component != "" {
			health = append(health, cfg)
		}
	}

	health = append(health, obs.getProfileHealth())
	if runtimeHealth := obs.getProfileRuntimeHealth(); runtimeHealth.Component != "" {
		health = append(health, runtimeHealth)
	}

	if obs.mergedRuntimeConfig.Value != nil || obs.mergedRuntimeConfig.Error != nil {
		health = append(health, obs.mergedRuntimeConfig.ToUpstreamComponentHealth(
			"RuntimeConfig",
			func(cfg *aimv1alpha1.AIMRuntimeConfigCommon) controllerutils.ComponentHealth {
				return controllerutils.ComponentHealth{
					State:  constants.AIMStatusReady,
					Reason: "RuntimeConfigResolved",
				}
			},
		))
	}
	if obs.mergedRuntimeConfig.Value != nil &&
		obs.mergedRuntimeConfig.Value.AdditionalCABundleRef != nil {
		health = append(health, obs.additionalCABundle.ToUpstreamComponentHealth(
			"AdditionalCABundle",
			func(bundle *corev1.ConfigMap) controllerutils.ComponentHealth {
				if bundle == nil {
					return controllerutils.ComponentHealth{
						State:   constants.AIMStatusReady,
						Reason:  "AdditionalCABundleSkipped",
						Message: "Configured CA bundle was unavailable during reconciliation; using public roots only",
					}
				}
				return controllerutils.ComponentHealth{
					State:  constants.AIMStatusReady,
					Reason: "AdditionalCABundleResolved",
				}
			},
		))
	}

	// When the profile is in a terminal non-ready state (unresolved or
	// base profile), the planner intentionally skips creating the ProfileCache,
	// InferenceService, and HTTPRoute (see PlanResources). Reporting those
	// downstream components as "Creating"/"not found" in that case is
	// misleading — the controller is not creating anything. Surface only
	// the gating Profile condition so the user sees a single, accurate
	// reason (ProfileNotFound, ModelHasNoProfiles or BaseProfile) on both ProfileReady and
	// the aggregate Ready condition. Profile health is still
	// progressing-aware: a resolved-but-not-yet-ready profile keeps
	// downstream conditions visible so users see cache / ISVC progress.
	if obs.resolvedProfileSpec == nil || !obs.isDeployable() {
		return health
	}

	if obs.hasModelSources {
		health = append(health, obs.getProfileCacheHealth())
	}
	// Only report InferenceService health once the fetch has actually
	// produced a result (value or error). Skipping on a zero fetch avoids
	// spurious "not found" conditions on the first reconcile pass when the
	// profile has not yet been resolved.
	if obs.inferenceService.Value != nil || obs.inferenceService.Error != nil {
		health = append(health, obs.getInferenceServiceHealth())
	}
	if obs.llmInferenceService.Value != nil || obs.llmInferenceService.Error != nil {
		health = append(health, llmInferenceServiceComponentHealth(
			obs.llmInferenceService, obs.llmInferenceServicePods, obs.llmWorkloadDeployment,
		))
	}
	if podsHealth, ok := llmWorkloadPodsComponentHealth(ctx, clientset, obs.service, obs.hpa, obs.llmInferenceServicePods); ok {
		health = append(health, podsHealth)
	}

	// Predictor pod health (downstream). A healthily-idled scale-to-zero
	// service reports Ready (ScaledToZero) instead of stalling at "no pods"
	// forever.
	if podsHealth, ok := v1alpha1service.InferenceServicePodsComponentHealth(
		ctx, clientset, obs.service, obs.hpa, obs.inferenceServicePods,
	); ok {
		health = append(health, podsHealth)
	}

	// HPA health (autoscaling configured). The activation metric never gates
	// readiness under scale-to-zero.
	if hpaHealth := v1alpha1service.HPAComponentHealth(
		obs.service,
		obs.hpa,
		obs.workloadPodCount(),
		obs.workloadReady(),
	); hpaHealth.Component != "" {
		health = append(health, hpaHealth)
	}

	if route := v1alpha1service.HTTPRouteComponentHealth(obs.service, obs.mergedRuntimeConfig.Value, obs.httpRoute); route.Component != "" {
		health = append(health, route)
	}

	if aimadapter.IsActive(obs.service) {
		health = append(health, aimadapter.Health(obs.adapterState, len(obs.service.Spec.Adapters)))
	}

	return health
}

// podItemCount returns the number of pods in a (possibly nil) pod-list fetch
// result, treating a missing or failed fetch as zero, as the shared HPA
// verdict expects.
func podItemCount(pods *controllerutils.FetchResult[*corev1.PodList]) int {
	if pods == nil || !pods.OK() || pods.Value == nil {
		return 0
	}
	return len(pods.Value.Items)
}

// getConfigHealth reports configuration errors produced during ComposeState
// (name generation, profile YAML assembly). Returning a zero value signals
// "no config component to report" so the framework does not emit a stray
// condition when there is nothing wrong.
func (obs ServiceObservation) getConfigHealth() controllerutils.ComponentHealth {
	if obs.configErr == nil {
		return controllerutils.ComponentHealth{}
	}
	if aimprofile.IsBaseImageUnresolved(obs.configErr) {
		return controllerutils.ComponentHealth{
			Component:      "ProfileConfig",
			State:          constants.AIMStatusDegraded,
			DependencyType: controllerutils.DependencyTypeUpstream,
			Errors: []error{
				controllerutils.NewMissingUpstreamDependencyError(
					aimprofile.ReasonBaseImageUnresolved,
					obs.configErr.Error(),
					obs.configErr,
				),
			},
		}
	}
	reason := "ProfileConfigInvalid"
	if obs.allocation.err != nil && errors.Is(obs.configErr, obs.allocation.err) {
		reason = aimv1alpha1.AIMServiceReasonAcceleratorAllocationUnsupported
	}
	return controllerutils.ComponentHealth{
		Component:      "ProfileConfig",
		State:          constants.AIMStatusFailed,
		DependencyType: controllerutils.DependencyTypeUpstream,
		Errors: []error{
			controllerutils.NewInvalidSpecError(
				reason,
				obs.configErr.Error(),
				obs.configErr,
			),
		},
	}
}

func (obs ServiceObservation) getProfileCacheHealth() controllerutils.ComponentHealth {
	health := controllerutils.ComponentHealth{
		Component:      "ProfileCache",
		DependencyType: controllerutils.DependencyTypeDownstream,
	}

	if !obs.profileCache.OK() {
		// SelectBestShared skips Shared caches whose status lags their spec, so
		// profileCache is NotFound when FindReadyShared reports that every
		// matching cache is stale: the cache exists but is not usable yet.
		var stale *profilecache.StatusStaleError
		if obs.profileCache.IsNotFound() && errors.As(obs.runtimeProfileCache.Error, &stale) &&
			obs.service.Spec.GetCachingMode() != aimv1alpha1.CachingModeDedicated {
			health.State = constants.AIMStatusProgressing
			health.Reason = "ProfileCacheNotReady"
			health.Message = "Shared " + stale.Error()
			return health
		}
		if obs.profileCache.IsNotFound() {
			health.State = constants.AIMStatusProgressing
			health.Reason = "ProfileCacheNotFound"
			health.Message = "Profile cache not yet created"
			return health
		}
		health.State = constants.AIMStatusFailed
		health.Reason = reasonFetchError
		health.Message = obs.profileCache.Error.Error()
		health.Errors = []error{obs.profileCache.Error}
		return health
	}

	pc := obs.profileCache.Value
	if pc.Status.Status == constants.AIMStatusReady {
		health.State = constants.AIMStatusReady
		health.Reason = "ProfileCacheReady"
		health.Message = "Profile cache is ready"
		return health
	}

	health.State = constants.AIMStatusProgressing
	health.Reason = "ProfileCacheNotReady"
	health.Message = fmt.Sprintf("Profile cache %s is %s", pc.Name, pc.Status.Status)
	// Carry the cache's Ready-condition detail so the root cause is visible
	// directly on the service, mirroring how the cache folds its artifacts.
	for _, cond := range pc.Status.Conditions {
		if cond.Type == controllerutils.ConditionTypeReady && cond.Message != "" {
			health.Message = fmt.Sprintf("Profile cache %s is %s: %s", pc.Name, pc.Status.Status, cond.Message)
			break
		}
	}
	health.Message += profilecache.PausedNote(pc)
	return health
}

func (obs ServiceObservation) getProfileRuntimeHealth() controllerutils.ComponentHealth {
	if !obs.profileRuntimeFetched() ||
		obs.resolvedProfileSpec == nil ||
		!obs.profileReadyForService() {
		return controllerutils.ComponentHealth{}
	}
	if obs.hasModelSources && !obs.profileCacheReady {
		return controllerutils.ComponentHealth{}
	}

	health := controllerutils.ComponentHealth{
		Component:      "ProfileRuntime",
		DependencyType: controllerutils.DependencyTypeDownstream,
	}
	var staleCache *profilecache.StatusStaleError
	if !errors.As(obs.runtimeProfileCache.Error, &staleCache) && hasUnexpectedFetchError(obs.runtimeProfileCache.Error) {
		health.Errors = append(
			health.Errors,
			fmt.Errorf("resolve Shared AIMProfileCache for projected runtime: %w", obs.runtimeProfileCache.Error),
		)
	}
	results := []struct {
		name  string
		err   error
		found bool
	}{
		{name: "ServingRuntime", err: obs.profileRuntime.Error, found: obs.profileRuntime.Value != nil},
		{name: "ConfigMap", err: obs.profileRuntimeConfigMap.Error, found: obs.profileRuntimeConfigMap.Value != nil},
	}
	if obs.servesLLM {
		results = append(results, struct {
			name  string
			err   error
			found bool
		}{name: "LLMInferenceServiceConfig", err: obs.profileLLMConfig.Error, found: obs.profileLLMConfig.Value != nil})
	}

	// Inspect both lookups before reporting ordinary materialization progress.
	// One missing sibling must not hide an infrastructure/RBAC failure fetching
	// the other sibling.
	for _, result := range results {
		if hasUnexpectedFetchError(result.err) {
			health.Errors = append(health.Errors, fmt.Errorf("fetch projected profile %s: %w", result.name, result.err))
		}
	}
	if len(health.Errors) > 0 {
		causes := make([]string, len(health.Errors))
		for i, err := range health.Errors {
			causes[i] = err.Error()
		}
		health.State = constants.AIMStatusFailed
		health.Reason = reasonFetchError
		health.Message = "Failed to resolve projected profile runtime dependencies: " + strings.Join(causes, "; ")
		return health
	}
	if staleCache != nil {
		health.State = constants.AIMStatusProgressing
		health.Reason = reasonProfileRuntimeConverging
		health.Message = "Shared " + staleCache.Error()
		return health
	}

	for _, result := range results {
		if !result.found {
			health.State = constants.AIMStatusProgressing
			health.Reason = "ProfileRuntimeMaterializing"
			health.Message = "Materializing profile ServingRuntime and ConfigMap before creating the InferenceService"
			return health
		}
	}
	if !obs.profileRuntimeCurrent() {
		health.State = constants.AIMStatusProgressing
		health.Reason = reasonProfileRuntimeConverging
		health.Message = "Waiting for the profile ServingRuntime and ConfigMap to reflect the current profile and cache state"
		return health
	}

	health.State = constants.AIMStatusReady
	health.Reason = "ProfileRuntimeReady"
	health.Message = "Profile ServingRuntime and ConfigMap are ready"
	return health
}

const (
	profileComponent = "Profile"
	// profileReadyCondition is the condition the framework writes for
	// profileComponent.
	profileReadyCondition = profileComponent + controllerutils.ComponentConditionSuffix
)

func (obs ServiceObservation) getProfileHealth() controllerutils.ComponentHealth {
	health := controllerutils.ComponentHealth{
		Component:      profileComponent,
		DependencyType: controllerutils.DependencyTypeUpstream,
	}

	// Resolver list failures (transient infra/RBAC issues) populate
	// Error on the relevant FetchResult; surface them as infrastructure
	// errors so the framework lights up DependenciesReachable=False
	// rather than the terminal ProfileNotFound user-config reason.
	if obs.profile.Error != nil && !obs.profile.IsNotFound() {
		health.State = constants.AIMStatusFailed
		health.Errors = []error{obs.profile.Error}
		return health
	}
	if obs.clusterProfile.Error != nil && !obs.clusterProfile.IsNotFound() {
		health.State = constants.AIMStatusFailed
		health.Errors = []error{obs.clusterProfile.Error}
		return health
	}

	if obs.resolvedProfileSpec != nil {
		// Base-profile rejection: a profile that has not yet been derived
		// (no aimId or no modelSources) cannot back an AIMService. Selector
		// path label-filtering already excludes role=base profiles, but
		// the resolved profile's own `status.deployable` is the source of
		// truth — defensively check it for the by-name path where a user
		// can target a base profile directly. We accept a spec-based
		// fallback for the (rare) transient state where the AIMProfile
		// reconciler hasn't yet stamped `status.deployable=true` on a
		// structurally-deployable profile, so we don't briefly degrade
		// healthy services.
		if !obs.isDeployable() {
			health.State = constants.AIMStatusFailed
			health.Reason = aimv1alpha1.AIMServiceReasonBaseProfile
			health.Message = fmt.Sprintf(
				"Profile %s is not deployable (base profile); set spec.aimId and spec.modelSources or use a different profile",
				obs.profileName,
			)
			return health
		}
		if obs.profileReadyForService() {
			health.State = constants.AIMStatusReady
			health.Reason = aimv1alpha1.AIMServiceReasonProfileResolved
			if obs.serviceResourceMatchEvaluated {
				health.Message = fmt.Sprintf("Profile %s matches nodes with the service resource override", obs.profileName)
			} else {
				health.Message = fmt.Sprintf("Profile %s is ready", obs.profileName)
			}
			return health
		}
		// Waiting for nodes is expected, for example while a held service's
		// pods still serve, so it doesn't log at error level.
		if obs.serviceResourceMatchEvaluated && obs.serviceResourceMatchingNodes() == 0 {
			health.State = constants.AIMStatusNotAvailable
			health.UserFixable = true
			if byAllocation := obs.serviceResourceMatchByAllocation(); obs.allocation.mode != "" &&
				byAllocation.DevicePlugin+byAllocation.DRA > 0 {
				health.Reason = aimv1alpha1.AIMServiceReasonNoNodesForAllocation
				health.Message = noNodesForAllocationMessage(obs.profileName, obs.allocation, byAllocation, true)
				return health
			}
			health.Reason = aimv1alpha1.AIMServiceReasonProfileNotReady
			health.Message = fmt.Sprintf("No cluster nodes match profile %s with the service resource override", obs.profileName)
			if obs.allocation.mode != "" {
				health.Message += fmt.Sprintf(" and %s allocation", obs.allocation.mode)
			}
			return health
		}
		if obs.resolvedProfileStatus != nil && obs.resolvedProfileStatus.Status == constants.AIMStatusReady &&
			!obs.allocationHasNodes() {
			health.State = constants.AIMStatusNotAvailable
			health.UserFixable = true
			health.Reason = aimv1alpha1.AIMServiceReasonNoNodesForAllocation
			health.Message = noNodesForAllocationMessage(obs.profileName, obs.allocation, obs.resolvedProfileStatus.MatchingNodesByAllocation, false)
			return health
		}
		if obs.resourceMatchNodeErr != nil {
			health.State = constants.AIMStatusFailed
			health.Reason = "NodeListFailed"
			health.Message = "Failed to list cluster nodes for service resource matching"
			health.Errors = []error{obs.resourceMatchNodeErr}
			return health
		}
		health.State = constants.AIMStatusProgressing
		health.Reason = aimv1alpha1.AIMServiceReasonProfileNotReady
		health.Message = fmt.Sprintf("Profile %s is not ready yet", obs.profileName)
		return health
	}

	// ProfileNotFound is terminal until the user changes the spec or
	// creates a matching profile, so emit a Failed state (not Pending).
	// This makes the framework's Ready aggregator surface
	// reason=ProfileNotFound on the aggregate Ready condition, matching
	// the BaseProfile path. A Pending state would otherwise be
	// rolled up as the generic "Progressing" reason because the
	// framework's firstErrorComponent picker only considers Failed/
	// Degraded/NotAvailable states (see processComponentStatus in
	// internal/controller/utils/reconciler.go).
	health.State = constants.AIMStatusFailed
	health.UserFixable = true
	health.Reason = aimv1alpha1.AIMServiceReasonProfileNotFound
	if reason := obs.resolution.notFoundReason; reason != "" {
		health.Reason = reason
	}
	if msg := obs.resolution.notFoundMessage; msg != "" {
		health.Message = msg
	} else {
		health.Message = "No profile found for service"
	}
	return health
}

func (obs ServiceObservation) getInferenceServiceHealth() controllerutils.ComponentHealth {
	return v1alpha1service.InferenceServiceComponentHealth(
		obs.inferenceService,
		obs.inferenceServicePods,
		obs.predictorDeployment,
	)
}

// FetchRemoteState fetches the profile, profile cache, AIMRuntimeConfig, and
// existing downstream resources for a profile-based AIMService.
func (r *ProfileServiceReconciler) FetchRemoteState(
	ctx context.Context,
	c client.Client,
	reconcileCtx controllerutils.ReconcileContext[*aimv1alpha2.AIMService],
) ServiceFetchResult {
	service := reconcileCtx.Object
	logger := log.FromContext(ctx).WithValues(
		"phase", "fetch",
		"pipeline", "profile",
		"service", service.Name,
		"namespace", service.Namespace,
	)

	result := ServiceFetchResult{service: service}
	result.servingAPI = resolveServingAPI(service)
	result.servesLLM = result.servingAPI == aimv1alpha1.ServingAPILLMInferenceService && r.LLMInferenceService.Enabled

	// KServe's ConfigMap and the workload Deployment carry no AIM labels, so
	// the cache leaves them out.
	reader := client.Reader(c)
	if r.APIReader != nil {
		reader = r.APIReader
	}
	if result.servesLLM {
		result.kserveNamespace = r.LLMInferenceService.KServeNamespace
		result.kserveConfig = fetchKServeConfig(ctx, reader, result.kserveNamespace)
		result.llmBaseRefs = fetchLLMBaseRefs(ctx, c, service, result.kserveNamespace)
		result.llmInferenceService = fetchLLMInferenceService(ctx, c, service)
		if result.llmInferenceService.OK() && result.llmInferenceService.Value != nil {
			llmService := result.llmInferenceService.Value
			result.hpa = v1alpha1service.FetchHPAForDeployment(ctx, c, llmService.Namespace, llmDeploymentName(llmService.Name))
			pods := fetchLLMWorkloadPods(ctx, c, llmService)
			result.llmInferenceServicePods = &pods
			result.llmWorkloadDeployment = controllerutils.FetchDirect(ctx, reader, client.ObjectKey{
				Namespace: llmService.Namespace,
				Name:      llmDeploymentName(llmService.Name),
			}, &appsv1.Deployment{})
		}
	} else {
		result.inferenceService = fetchInferenceService(ctx, c, service)
	}

	// Fetch the orphaned legacy inline-predictor profile ConfigMap, if any,
	// so PlanResources can garbage-collect it on the first post-upgrade
	// reconcile. Only ever a Get by the deterministic legacy name; a name-gen
	// failure or a not-found result is handled downstream (cleanup is skipped).
	result.legacyProfileConfigMap = fetchLegacyProfileConfigMap(ctx, c, service)

	children := []client.ListOption{client.InNamespace(service.Namespace), client.MatchingLabels{serviceControllerNameLabel: service.Name}}
	result.serviceProfileCaches = controllerutils.FetchList(ctx, c, &aimv1alpha2.AIMProfileCacheList{}, children...)
	result.serviceOverlayProfiles = controllerutils.FetchList(ctx, c, &aimv1alpha2.AIMProfileList{}, children...)

	// Fetch HPA and predictor pods if the InferenceService exists. The HPA is
	// only present when KServe has created the predictor (KEDA names it
	// keda-hpa-{isvc}-predictor). Pods feed the shared scale-to-zero idle
	// verdict so a healthily-idled service reports Ready rather than stalling
	// at "no pods" forever. The predictor Deployment tells whether ready pods
	// belong to the current revision.
	if result.inferenceService.OK() && result.inferenceService.Value != nil {
		isvc := result.inferenceService.Value
		result.hpa = v1alpha1service.FetchHPA(ctx, c, isvc)
		pods := v1alpha1service.FetchPredictorPods(ctx, c, isvc)
		result.inferenceServicePods = &pods
		result.predictorDeployment = controllerutils.Fetch(ctx, c, client.ObjectKey{
			Namespace: isvc.Namespace,
			Name:      isvc.Name + constants.PredictorServiceSuffix,
		}, &appsv1.Deployment{})
	}
	result.staleAutoscaling = fetchStaleAutoscaling(ctx, reader, service, result.hpa, result.servesLLM)

	// Fetch the merged AIMRuntimeConfig. It supplies routing (HTTPRoute),
	// label-propagation and accelerator-allocation settings.
	// FetchMergedRuntimeConfig falls back to the default cluster-scoped
	// AIMClusterRuntimeConfig when the ref is empty.
	runtimeConfigRef := service.Spec.RuntimeConfigRef
	result.mergedRuntimeConfig = aimruntimeconfig.FetchMergedRuntimeConfig(ctx, c, runtimeConfigRef.Name, service.Namespace)

	// Resolve the profile using whichever of the four supported shapes the
	// AIMService spec authored (name, model, model+selector, selector). The
	// resolver desugars spec.model.name into selector.modelRef.name, forces
	// role=Deployable, and emits a ProfileSelectorAmbiguous event when more
	// than one candidate tied under ranking.
	result.profile, result.clusterProfile, result.resolution = resolveProfileCandidates(ctx, c, r.Recorder, service,
		allocationInput{service: service, servesLLM: result.servesLLM, runtimeConfig: result.mergedRuntimeConfig.Value})

	// If the resolver picked a candidate, fetch any service-owned overlay
	// derived from it (so ComposeState can switch downstream resolution
	// onto the overlay) and the AIMProfileCache feeding the projected
	// ServingRuntime.
	seedObs := ServiceObservation{ServiceFetchResult: result}
	seedObs.resolveFetchedProfile()
	resourceMatchSpec := seedObs.resolvedProfileSpec
	if seedObs.resolvedProfileSpec != nil {
		cacheProfileName := seedObs.profileName
		cacheProfileScope := seedObs.profileScope
		if needsServiceOverlay(service) {
			overlay, overlaySpec, err := buildServiceOverlayProfile(service, seedObs)
			if err == nil {
				resourceMatchSpec = &overlaySpec
				cacheProfileName = overlay.Name
				// Overlays are always namespace-scoped AIMProfiles in
				// the service's own namespace, regardless of the
				// underlying seed's scope.
				cacheProfileScope = aimv1alpha1.AIMResolutionScopeNamespace
				result.overlayProfile = controllerutils.Fetch(ctx, c, client.ObjectKey{
					Namespace: service.Namespace,
					Name:      overlay.Name,
				}, &aimv1alpha2.AIMProfile{})
			}
		}
		result.profileCache = fetchProfileCache(ctx, c, service, cacheProfileName, cacheProfileScope)
		runtimeCache, runtimeCacheErr := profilecache.FindReadyShared(
			ctx,
			c,
			service.Namespace,
			cacheProfileName,
			cacheProfileScope,
		)
		result.runtimeProfileCache = controllerutils.FetchResult[*aimv1alpha2.AIMProfileCache]{
			Value: runtimeCache,
			Error: runtimeCacheErr,
		}

		// Profile status reflects the profile's own defaults, but service
		// resources are a documented per-key overlay. Fetch nodes here so
		// ComposeState can evaluate the final service footprint, and an
		// oversized base default doesn't block a smaller, valid service.
		if service.Spec.Resources != nil && aimprofile.HasProfileAcceleratorRequirement(*resourceMatchSpec) {
			inventory, err := aimprofile.ListNodeInventory(ctx, c, r.DRAAPIServed)
			if err != nil {
				result.resourceMatchNodeErr = err
			} else {
				result.resourceMatchNodes = inventory
			}
		}

		// Fetch both namespaced projection resources before planning the ISVC.
		// Cluster profiles only project a bare ClusterServingRuntime eagerly; the
		// namespaced ServingRuntime and ConfigMap must be present first so KServe
		// cannot render an initial pod without the profile mount. The allocation
		// mode, decided in ComposeState, picks between the profile's runtime and
		// its DRA variant, so a GPU profile fetches both.
		runtimeName := serving.RuntimeName(cacheProfileName)
		result.profileRuntime = controllerutils.Fetch(ctx, c, client.ObjectKey{
			Namespace: service.Namespace,
			Name:      runtimeName,
		}, &kservev1alpha1.ServingRuntime{})
		result.profileRuntimeConfigMap = controllerutils.Fetch(ctx, c, client.ObjectKey{
			Namespace: service.Namespace,
			Name:      runtimeName,
		}, &corev1.ConfigMap{})
		if resourceMatchSpec.AcceleratorType == aimv1alpha1.AcceleratorTypeGPU {
			if r.DRAAPIServed {
				result.claimTemplates = fetchResourceClaimTemplates(ctx, c, service)
			}
			if !result.servesLLM {
				result.draRuntime = fetchProfileRuntime(ctx, c, service.Namespace, serving.DRARuntimeName(cacheProfileName, *resourceMatchSpec))
			}
		}
		if result.servesLLM {
			result.profileLLMConfig = controllerutils.Fetch(ctx, c, client.ObjectKey{
				Namespace: service.Namespace,
				Name:      runtimeName,
			}, &kservev1alpha2.LLMInferenceServiceConfig{})
		}
	}

	bundleReader := client.Reader(c)
	if r.APIReader != nil {
		bundleReader = r.APIReader
	}
	result.additionalCABundle = trust.FetchAdditionalCABundle(
		ctx,
		bundleReader,
		service.Namespace,
		result.mergedRuntimeConfig.Value,
	)

	// Fetch the workload's collector so the planner can create it, take it
	// over from KServe, or remove it when autoscaling no longer needs it.
	result.otelCollectorServed = r.OpenTelemetryCollectorServed
	result.managesOTelCollector = r.OpenTelemetryCollectorServed
	if !result.servesLLM {
		result.managesOTelCollector = v1alpha1service.ManagesPredictorOTelCollector(service, result.mergedRuntimeConfig.Value)
	}
	if isvcName, err := v1alpha1service.GenerateInferenceServiceName(service.Name, service.Namespace); err == nil {
		result.otelCollectorName = isvcName + constants.PredictorServiceSuffix
		if result.servesLLM {
			result.otelCollectorName = llmDeploymentName(isvcName)
		}
		if result.managesOTelCollector && result.otelCollectorServed {
			result.otelCollector = v1alpha1service.FetchOTelCollector(ctx, c, service.Namespace, result.otelCollectorName)
		}
	}

	// Fetch the HTTPRoute (only exists when routing is enabled on the service or
	// AIMRuntimeConfig).
	result.httpRoute = v1alpha1service.FetchHTTPRoute(ctx, c, service, result.mergedRuntimeConfig.Value)

	// Fetch the parent Gateway so the host-pinning guard can see how many
	// listeners it exposes (a multi-listener gateway requires a hostname pin).
	result.gateway = v1alpha1service.FetchGateway(ctx, c, service, result.mergedRuntimeConfig.Value)

	// Adapter staging dependencies (spec.adapters). The parent model artifact is
	// resolved indirectly via the profile cache's resolved artifacts (keyed on
	// the profile's modelId), so it is only available once the cache exists. The
	// remaining staging mechanics are shared via internal/aimadapter.
	if aimadapter.IsActive(service) {
		parent, parentErr := resolveAdapterParent(&seedObs, &result)
		result.adapterDeps = aimadapter.Fetch(ctx, c, service, parent)
		result.adapterDeps.ParentResolutionErr = parentErr
		result.servedModels = r.fetchServedModels(ctx, logger, service, result.servingPods())
	}

	logger.V(1).Info("Fetch complete",
		"profileFound", result.profile.OK() || result.clusterProfile.OK(),
		"profileCacheFound", result.profileCache.OK(),
		"isvcFound", result.inferenceService.OK(),
	)

	return result
}

// fetchServedModels lists the models each ready serving replica serves once
// status records a staged adapter, reusing an observation from within the
// reuse window. It returns an unfetched observation when no lister is
// configured or the serving pods are unknown.
func (r *ProfileServiceReconciler) fetchServedModels(
	ctx context.Context,
	logger logr.Logger,
	service *aimv1alpha2.AIMService,
	pods *controllerutils.FetchResult[*corev1.PodList],
) aimadapter.ServedModelObservation {
	if r.ServedModelLister == nil || !aimadapter.ShouldFetchServedModels(service) ||
		pods == nil || !pods.OK() || pods.Value == nil {
		return aimadapter.ServedModelObservation{}
	}
	observation := r.recentServedModels.Fetch(ctx, r.ServedModelLister, service.UID, pods.Value)
	if observation.FailedReplicas > 0 {
		logger.V(1).Info(
			"Served-model observation incomplete; keeping the last reported adapter load state",
			"replicas", observation.Replicas,
			"failedReplicas", observation.FailedReplicas,
			"failures", observation.Failures,
		)
	}
	return observation
}

// ComposeState interprets the fetch result and pre-computes derived artefacts
// (InferenceService name, profile YAML filename, and AIMService status.runtime)
// that multiple plan steps and the status decorator consume. Computing these in
// one place guarantees a single source of truth per reconcile cycle.
func (r *ProfileServiceReconciler) ComposeState(
	ctx context.Context,
	_ controllerutils.ReconcileContext[*aimv1alpha2.AIMService],
	fetch ServiceFetchResult,
) ServiceObservation {
	obs := ServiceObservation{ServiceFetchResult: fetch}
	obs.servingAPIErr = validateServingAPI(fetch.servingAPI, r.LLMInferenceService, fetch.kserveConfig)

	obs.resolveFetchedProfile()

	// If the AIMService declared spec.ProfileOverrides, build a service-owned
	// overlay AIMProfile from the resolved seed and switch every downstream
	// resolution (cache name, ConfigMap, KServe env wiring) onto the overlay.
	// Doing this before hasModelSources ensures the cache is sized against
	// the overlay's modelSources, not the seed's. Failures in override
	// application surface through configErr so the AIMService gets a clean
	// ConfigValid=False condition rather than silently stalling.
	//
	if obs.resolvedProfileSpec != nil &&
		needsServiceOverlay(fetch.service) {
		overlay, overlaySpec, err := buildServiceOverlayProfile(fetch.service, obs)
		if err != nil {
			obs.configErr = fmt.Errorf("apply service profile overrides: %w", err)
		} else {
			obs.desiredOverlayProfile = overlay
			obs.profileName = overlay.Name
			obs.profileScope = aimv1alpha1.AIMResolutionScopeNamespace

			// Validate against the DESIRED overlay spec, never the observed one.
			// The observed overlay lags by a reconcile whenever spec.profileOverrides
			// changes, so validating against it would judge the new spec by the old
			// overlay's contents — and because an invalid spec blocks apply
			// (reconciler.go: shouldApply excludes hasInvalidSpec), the corrected
			// overlay could never be written. That is a permanent deadlock, not a
			// transient lag.
			obs.resolvedProfileSpec = &overlaySpec
			if fetch.overlayProfile.OK() && fetch.overlayProfile.Value != nil {
				observed := fetch.overlayProfile.Value
				specCurrent := equality.Semantic.DeepEqual(
					observed.Spec.AIMProfileSpecCommon,
					overlaySpec,
				)
				statusCurrent := observed.Status.ObservedGeneration == observed.Generation
				if specCurrent && statusCurrent {
					obs.resolvedProfileStatus = &observed.Status
				} else {
					obs.resolvedProfileStatus = nil
				}
			} else {
				obs.resolvedProfileStatus = nil
			}
		}
	}

	if obs.resolvedProfileSpec != nil {
		obs.hasModelSources = len(obs.resolvedProfileSpec.ModelSources) > 0
	}

	if obs.resolvedProfileSpec != nil && fetch.service.Spec.Resources != nil {
		obs.effectiveResources = effectiveResourcesForService(
			fetch.service,
			obs.resolvedProfileSpec,
			obs.resolvedProfileStatus,
		)
		if err := validateResourceRequirements(obs.effectiveResources); err != nil {
			obs.configErr = fmt.Errorf("invalid service resources: %w", err)
		} else if aimprofile.HasProfileAcceleratorRequirement(*obs.resolvedProfileSpec) &&
			fetch.resourceMatchNodeErr == nil {
			obs.serviceResourceMatch = aimprofile.MatchProfileNodes(
				fetch.resourceMatchNodes,
				*obs.resolvedProfileSpec,
				obs.effectiveResources,
			)
			obs.serviceResourceMatchEvaluated = true
		}
	}

	if obs.hasModelSources && fetch.profileCache.OK() && fetch.profileCache.Value != nil {
		obs.profileCacheReady = fetch.profileCache.Value.Status.Status == constants.AIMStatusReady
	}

	decideServiceAllocation(&obs, time.Now())
	composeAllocation(&obs)
	r.composeDerivedNames(ctx, &obs)
	r.composeProfileRuntimeProjection(&obs)

	// AIMService status.runtime is always computed so the Replicas printcolumn
	// stays current even when routing, profile, or cache components are degraded.
	obs.runtimeStatus = v1alpha1service.ComputeRuntimeStatus(fetch.service, fetch.hpa)

	// Validate and interpret declared adapters (spec.adapters), and keep computing
	// while removed adapters are still being reclaimed (status carries Deleting).
	if aimadapter.IsActive(fetch.service) {
		// Validate against the effective resolved profile. Explicit
		// profileOverrides.features have already been applied to the desired
		// service-owned overlay by this point.
		if obs.resolvedProfileSpec != nil {
			supported := obs.resolvedProfileSpec.SupportsAdapters()
			fetch.adapterDeps.ProfileSupportsAdapters = &supported
		}
		obs.adapterState = aimadapter.ComposeWithRuntimeConfig(
			fetch.service,
			fetch.adapterDeps,
			fetch.mergedRuntimeConfig.Value,
			fetch.mergedRuntimeConfig.Error,
		)
		obs.adapterState.ServedModels = fetch.servedModels
	}

	if migrationPreservationPinActive(fetch.service) {
		if err := validateActiveMigrationPreservation(fetch.service, fetch.inferenceService); err != nil {
			obs.configErr = err
		}
	}

	return obs
}

func (r *ProfileServiceReconciler) composeProfileRuntimeProjection(obs *ServiceObservation) {
	if obs.configErr != nil ||
		!obs.profileRuntimeFetched() ||
		!obs.profileReadyForService() ||
		(obs.hasModelSources && !obs.profileCacheReady) {
		return
	}
	if hasUnexpectedFetchError(obs.profileRuntime.Error) ||
		hasUnexpectedFetchError(obs.profileRuntimeConfigMap.Error) ||
		hasUnexpectedFetchError(obs.runtimeProfileCache.Error) {
		return
	}

	backingProfile := obs.runtimeBackingProfile()
	if backingProfile == nil {
		return
	}

	state := runtimeprojection.ProjectionState{AnnotatedProfile: backingProfile}
	state.Cache = obs.runtimeProfileCache.Value
	runtimeName := obs.inferenceServiceRuntimeName()
	desired, err := runtimeprojection.DesiredForRuntime(obs.service.Namespace, runtimeName, state)
	if err != nil {
		obs.configErr = fmt.Errorf("build profile KServe ServingRuntime projection: %w", err)
		return
	}
	if desired.Runtime == nil || desired.ConfigMap == nil || desired.Owner == nil {
		obs.configErr = fmt.Errorf(
			"build profile KServe ServingRuntime projection: no ServingRuntime produced for name %q",
			runtimeName,
		)
		return
	}

	ownerRef := runtimeProjectionOwnerReference(desired.Owner)
	desired.Runtime.SetOwnerReferences([]metav1.OwnerReference{ownerRef})
	desired.ConfigMap.SetOwnerReferences([]metav1.OwnerReference{ownerRef})
	obs.desiredProfileRuntime = desired.Runtime
	obs.desiredProfileRuntimeConfigMap = desired.ConfigMap

	if obs.servesLLM {
		config, err := runtimeprojection.DesiredLLMInferenceServiceConfigForRuntime(obs.service.Namespace, runtimeName, state)
		if err != nil {
			obs.configErr = fmt.Errorf("build profile LLMInferenceServiceConfig projection: %w", err)
			return
		}
		config.SetOwnerReferences([]metav1.OwnerReference{ownerRef})
		obs.desiredProfileLLMConfig = config
	}
}

// inferenceServiceRuntimeName is the namespaced ServingRuntime the
// InferenceService references.
func (obs *ServiceObservation) inferenceServiceRuntimeName() string {
	if obs.profileRuntimeName != "" {
		return obs.profileRuntimeName
	}
	return serving.RuntimeName(obs.profileName)
}

// profileRuntimeCurrent requires both the effective projection content and the
// backing profile incarnation to match. The UID check prevents a same-name
// profile recreation from accepting siblings that remain subject to the old
// profile's garbage collection.
func (obs *ServiceObservation) profileRuntimeCurrent() bool {
	if !obs.profileRuntime.OK() ||
		obs.profileRuntime.Value == nil ||
		!obs.profileRuntimeConfigMap.OK() ||
		obs.profileRuntimeConfigMap.Value == nil ||
		obs.desiredProfileRuntime == nil ||
		obs.desiredProfileRuntimeConfigMap == nil {
		return false
	}

	observedHash, err := serving.RuntimeProjectionContentHash(
		obs.profileRuntime.Value,
		obs.profileRuntimeConfigMap.Value,
	)
	if err != nil {
		return false
	}
	expectedHash := obs.desiredProfileRuntime.GetAnnotations()[constants.AnnotationRuntimeProjectionContentHash]
	return expectedHash != "" &&
		observedHash == expectedHash &&
		obs.desiredProfileRuntimeConfigMap.GetAnnotations()[constants.AnnotationRuntimeProjectionContentHash] == expectedHash &&
		obs.profileRuntime.Value.GetAnnotations()[constants.AnnotationRuntimeProjectionContentHash] == expectedHash &&
		obs.profileRuntimeConfigMap.Value.GetAnnotations()[constants.AnnotationRuntimeProjectionContentHash] == expectedHash &&
		controllerOwnerUIDMatches(obs.profileRuntime.Value, obs.desiredProfileRuntime) &&
		controllerOwnerUIDMatches(obs.profileRuntimeConfigMap.Value, obs.desiredProfileRuntimeConfigMap) &&
		(!obs.servesLLM || obs.profileLLMConfigCurrent())
}

func controllerOwnerUIDMatches(actual, expected metav1.Object) bool {
	actualOwner := metav1.GetControllerOf(actual)
	expectedOwner := metav1.GetControllerOf(expected)
	return actualOwner != nil &&
		expectedOwner != nil &&
		expectedOwner.UID != "" &&
		actualOwner.UID == expectedOwner.UID
}

// profileRuntimeFetched reports whether FetchRemoteState looked up both
// namespaced projection resources. A Fetch call always produces either a value
// or an error, while an untouched FetchResult has neither.
func (obs *ServiceObservation) profileRuntimeFetched() bool {
	runtimeFetched := obs.profileRuntime.Value != nil || obs.profileRuntime.Error != nil
	configMapFetched := obs.profileRuntimeConfigMap.Value != nil || obs.profileRuntimeConfigMap.Error != nil
	llmConfigFetched := !obs.servesLLM || obs.profileLLMConfig.Value != nil || obs.profileLLMConfig.Error != nil
	return runtimeFetched && configMapFetched && llmConfigFetched
}

func hasUnexpectedFetchError(err error) bool {
	return err != nil && !apierrors.IsNotFound(err)
}

func (obs *ServiceObservation) runtimeBackingProfile() runtimeprojection.BackingProfile {
	if obs.desiredOverlayProfile != nil {
		if obs.overlayProfile.OK() && obs.overlayProfile.Value != nil {
			return obs.overlayProfile.Value
		}
		return nil
	}
	if obs.profileScope == aimv1alpha1.AIMResolutionScopeCluster {
		if obs.clusterProfile.OK() {
			return obs.clusterProfile.Value
		}
		return nil
	}
	if obs.profile.OK() {
		return obs.profile.Value
	}
	return nil
}

func runtimeProjectionOwnerReference(owner runtimeprojection.BackingProfile) metav1.OwnerReference {
	kind := "AIMClusterProfile"
	if _, ok := owner.(*aimv1alpha2.AIMProfile); ok {
		kind = "AIMProfile"
	}
	controller := true
	return metav1.OwnerReference{
		APIVersion: aimv1alpha2.GroupVersion.String(),
		Kind:       kind,
		Name:       owner.GetName(),
		UID:        owner.GetUID(),
		Controller: &controller,
	}
}

// isDeployable reports whether the resolved profile is allowed to back an
// AIMService. Trusts `status.deployable` when the producer has stamped it
// and falls back to the structural definition (aimId + modelSources both
// populated) to ride out the brief window where a fresh AIMProfile has
// not yet been observed by its own reconciler. Returns false when no
// profile has been resolved so callers can branch on the same predicate.
func (obs *ServiceObservation) isDeployable() bool {
	if obs.resolvedProfileSpec == nil {
		return false
	}
	if obs.resolvedProfileStatus != nil && obs.resolvedProfileStatus.Deployable {
		return true
	}
	return aimprofile.IsProfileDeployable(*obs.resolvedProfileSpec)
}

// profileReadyForService reports whether the resolved profile can back this
// service. Without a service resource override, the profile controller remains
// authoritative. With one, the service's fully merged footprint is authoritative
// for node capacity, so a matching override can rescue a NotAvailable profile.
func (obs *ServiceObservation) profileReadyForService() bool {
	if obs.resolvedProfileSpec == nil || obs.resolvedProfileStatus == nil {
		return false
	}
	if obs.service != nil && obs.service.Spec.Resources != nil &&
		aimprofile.HasProfileAcceleratorRequirement(*obs.resolvedProfileSpec) {
		return (obs.resolvedProfileStatus.Status == constants.AIMStatusReady ||
			obs.resolvedProfileStatus.Status == constants.AIMStatusNotAvailable) &&
			obs.serviceResourceMatchEvaluated &&
			obs.serviceResourceMatchingNodes() > 0
	}
	return obs.resolvedProfileStatus.Status == constants.AIMStatusReady && obs.allocationHasNodes()
}

// serviceResourceMatchingNodes counts the nodes that fit the service resource
// override with the service's allocation mode.
func (obs *ServiceObservation) serviceResourceMatchingNodes() int32 {
	if obs.allocation.dra() {
		return obs.serviceResourceMatch.DRAMatchingNodes
	}
	return obs.serviceResourceMatch.MatchingNodes
}

// serviceResourceMatchByAllocation counts the nodes that fit the service
// resource override, per allocation mode.
func (obs *ServiceObservation) serviceResourceMatchByAllocation() *aimv1alpha2.AIMProfileMatchingNodes {
	return &aimv1alpha2.AIMProfileMatchingNodes{
		DevicePlugin: obs.serviceResourceMatch.MatchingNodes,
		DRA:          obs.serviceResourceMatch.DRAMatchingNodes,
	}
}

// allocationHasNodes reports whether a node can serve the profile with the
// service's allocation mode. Profiles without GPUs need no allocation.
func (obs *ServiceObservation) allocationHasNodes() bool {
	if obs.allocation.mode == "" {
		return true
	}
	return allocationAvailable(obs.allocation, obs.resolvedProfileStatus)
}

func (obs *ServiceObservation) resolveFetchedProfile() {
	if obs.profile.OK() && obs.profile.Value != nil {
		obs.resolvedProfileSpec = &obs.profile.Value.Spec.AIMProfileSpecCommon
		obs.resolvedProfileStatus = &obs.profile.Value.Status
		obs.profileName = obs.profile.Value.Name
		obs.profileScope = aimv1alpha1.AIMResolutionScopeNamespace
	} else if obs.clusterProfile.OK() && obs.clusterProfile.Value != nil {
		obs.resolvedProfileSpec = &obs.clusterProfile.Value.Spec.AIMProfileSpecCommon
		obs.resolvedProfileStatus = &obs.clusterProfile.Value.Status
		obs.profileName = obs.clusterProfile.Value.Name
		obs.profileScope = aimv1alpha1.AIMResolutionScopeCluster
	}
}

// composeDerivedNames assembles the InferenceService name and the profile YAML
// filename on the observation. Any failure is captured on configErr so the plan
// phase can skip cleanly while the framework surfaces the error through the
// component health pipeline.
func (r *ProfileServiceReconciler) composeDerivedNames(ctx context.Context, obs *ServiceObservation) {
	service := obs.service
	logger := log.FromContext(ctx).WithName("compose").WithValues("pipeline", "profile")

	isvcName, err := v1alpha1service.GenerateInferenceServiceName(service.Name, service.Namespace)
	if err != nil {
		logger.Error(err, "failed to generate InferenceService name", "service", service.Name)
		obs.configErr = fmt.Errorf("generate InferenceService name: %w", err)
		return
	}
	obs.isvcName = isvcName

	if obs.resolvedProfileSpec == nil {
		return
	}

	// Only the filename is consumed downstream (buildFrameworkEnvVars wires it
	// into the AIM model-serving process environment); the referenced KServe
	// ServingRuntime now carries the projected profile ConfigMap, so the service
	// no longer keeps the rendered YAML bytes.
	filename, err := profileFilename(obs.resolvedProfileSpec)
	if err != nil {
		logger.Error(err, "failed to resolve profile YAML filename",
			"service", service.Name, "profile", obs.profileName)
		obs.configErr = fmt.Errorf("resolve profile YAML filename: %w", err)
		return
	}
	obs.profileYAMLName = filename
	obs.profileAssembled = true
}

// planProfileRuntimeMaterialization applies any missing namespaced projection
// resources and reports whether InferenceService creation or update must be
// deferred. An existing InferenceService keeps serving through its old runtime
// reference until the newly resolved profile's complete projection is ready.
func planProfileRuntimeMaterialization(
	planResult *controllerutils.PlanResult,
	obs ServiceObservation,
	logger logr.Logger,
) bool {
	if !obs.profileRuntimeFetched() || obs.profileRuntimeCurrent() {
		return false
	}
	if hasUnexpectedFetchError(obs.profileRuntime.Error) ||
		hasUnexpectedFetchError(obs.profileRuntimeConfigMap.Error) ||
		hasUnexpectedFetchError(obs.profileLLMConfig.Error) ||
		hasUnexpectedFetchError(obs.runtimeProfileCache.Error) {
		// The component health reports the fetch failure and lets the pipeline
		// choose auth handling or exponential backoff; a stale Shared
		// AIMProfileCache is reported as converging and the AIMProfileCache watch
		// re-enqueues the service once its status catches up or its pause is
		// lifted. Keep the existing ISVC untouched, but do not add a fixed
		// one-second retry here.
		return true
	}

	// Apply only the missing projection resources, repairing a partially
	// deleted ServingRuntime or ConfigMap. They are applied under the runtime
	// projection's field manager: the projection controller re-applies them
	// as the profile changes, and a field another manager owns would outlive
	// that apply. Owner references were pre-set to the backing profile, so the
	// objects keep the shared lifecycle instead of one AIMService owning them.
	if obs.profileRuntime.Value == nil && obs.desiredProfileRuntime != nil {
		planResult.ApplyAs(obs.desiredProfileRuntime, constants.FieldManagerRuntimeProjection)
		planResult.SkipLabelPropagation(obs.desiredProfileRuntime)
		planResult.ExcludeLabels(obs.desiredProfileRuntime, serviceControllerNameLabel)
	}
	if obs.profileRuntimeConfigMap.Value == nil && obs.desiredProfileRuntimeConfigMap != nil {
		planResult.ApplyAs(obs.desiredProfileRuntimeConfigMap, constants.FieldManagerRuntimeProjection)
		planResult.SkipLabelPropagation(obs.desiredProfileRuntimeConfigMap)
		planResult.ExcludeLabels(obs.desiredProfileRuntimeConfigMap, serviceControllerNameLabel)
	}
	if obs.servesLLM && obs.profileLLMConfig.Value == nil && obs.desiredProfileLLMConfig != nil {
		planResult.ApplyAs(obs.desiredProfileLLMConfig, constants.FieldManagerRuntimeProjection)
		planResult.SkipLabelPropagation(obs.desiredProfileLLMConfig)
		planResult.ExcludeLabels(obs.desiredProfileLLMConfig, serviceControllerNameLabel)
	}
	planResult.RequestRequeueAfter(time.Second)
	logger.V(1).Info("Profile ServingRuntime and ConfigMap not ready; deferring ISVC reconciliation",
		"profile", obs.profileName,
		"servingRuntimeFound", obs.profileRuntime.Value != nil,
		"configMapFound", obs.profileRuntimeConfigMap.Value != nil,
		"contentCurrent", obs.profileRuntimeCurrent())
	return true
}

// PlanResources determines the resources to create or update for the profile
// pipeline.
func (r *ProfileServiceReconciler) PlanResources(
	ctx context.Context,
	_ controllerutils.ReconcileContext[*aimv1alpha2.AIMService],
	obs ServiceObservation,
) controllerutils.PlanResult {
	logger := log.FromContext(ctx).WithName("plan").WithValues("pipeline", "profile")
	service := obs.service

	planResult := controllerutils.PlanResult{}
	if requeueAfter := v1alpha1service.ActivationMetricRequeueAfter(
		service,
		obs.mergedRuntimeConfig.Value,
		obs.hpa,
		obs.workloadPodCount(),
		time.Now(),
	); requeueAfter > 0 {
		planResult.RequestRequeueAfter(requeueAfter)
	}
	if switchAt := obs.allocation.switchAt; switchAt != nil {
		planResult.RequestRequeueAfter(time.Until(switchAt.Time))
	}
	// Requested before the early returns below: an existing serving workload
	// keeps serving through a configuration error, and adapters can still be
	// loaded and unloaded in it, so their reported load state stays accurate.
	planResult.RequestRequeueAfter(aimadapter.ServedModelPollRequeueAfter(service, obs.adapterState, time.Now()))

	if obs.configErr != nil {
		logger.V(1).Info("Config error, skipping resource planning", "err", obs.configErr.Error())
		return planResult
	}
	if obs.servingAPIErr != nil {
		logger.V(1).Info("Serving API not supported, skipping resource planning", "err", obs.servingAPIErr.Error())
		// KServe's TLS setting lives in a ConfigMap the operator does not watch.
		var apiErr *servingAPIError
		if errors.As(obs.servingAPIErr, &apiErr) && apiErr.reason == aimv1alpha1.AIMServiceReasonLLMInferenceServiceTLSEnabled {
			planResult.RequestRequeueAfter(kserveConfigPollInterval)
		}
		return planResult
	}

	// Migration cleanup is independent of profile/cache readiness, but waits
	// until the persisted InferenceService is current, Ready, and no longer
	// references the legacy service-owned profile ConfigMap.
	planLegacyProfileConfigMapCleanup(&planResult, obs, logger)

	// v1alpha2 quick-start: a service authored with spec.model.image may
	// have no AIMModel yet. Plant the seed (dedicated, owned
	// by this service) so the v1alpha2 model controller runs discovery
	// and the next reconcile resolves via the standard model-ref path.
	// Skip everything else this pass — there is nothing to apply until
	// the model materialises a Ready AIMProfile.
	if shouldPlanAutoCreatedModel(obs) {
		autoModel, err := buildAutoCreatedAIMModel(service, obs.resolution.autoModelImage)
		if err != nil {
			logger.Error(err, "failed to build auto-created AIMModel",
				"image", obs.resolution.autoModelImage)
			return planResult
		}
		logger.V(1).Info("planning dedicated auto-created AIMModel for image-shape service",
			"image", obs.resolution.autoModelImage, "name", autoModel.Name)
		planResult.Apply(autoModel)
		return planResult
	}

	if obs.resolvedProfileSpec == nil {
		logger.V(1).Info("No profile resolved, skipping resource planning")
		return planResult
	}

	// Reject base profiles up-front: status.deployable=false means the
	// profile is missing aimId or modelSources and cannot back a KServe
	// ServingRuntime or ClusterServingRuntime. getProfileHealth already surfaces
	// the condition; the explicit gate here keeps cache, overlay, and
	// InferenceService resources from being applied against an unfinished spec.
	if !obs.isDeployable() {
		logger.V(1).Info("Profile is a base profile (status.deployable=false); skipping resource planning",
			"profile", obs.profileName)
		return planResult
	}

	if obs.desiredOverlayProfile != nil {
		planResult.Apply(obs.desiredOverlayProfile)
	}

	if !obs.profileReadyForService() {
		logger.V(1).Info("Profile not ready, skipping resource planning", "profile", obs.profileName)
		return planResult
	}

	// 1. Plan the service-owned overlay AIMProfile, if spec.profileOverrides
	// asked us to materialise one. Always service-owned (Apply, not
	// ApplyWithoutOwnerRef) so the overlay GCs with the AIMService — every
	// downstream resource (cache, ConfigMap, ISVC) is now keyed against the
	// overlay's name via obs.profileName, so leaving an orphan overlay
	// behind would leave a stale, cache-eligible profile in the namespace.
	// 2. Plan AIMProfileCache if the profile has model sources.
	//
	// Cache ownership tracks the service's caching mode:
	//   - Shared: applied without an owner reference so the cache persists
	//     across service deletions and is shared by every service in the
	//     namespace that resolves to the same AIMProfile.
	//   - Dedicated: applied with the AIMService as owner so the cache (and
	//     transitively its Artifacts/PVC) is garbage-collected when the
	//     service is deleted.
	if obs.hasModelSources {
		if pc := planProfileCache(service, obs); pc != nil {
			if service.Spec.GetCachingMode() == aimv1alpha1.CachingModeShared {
				planResult.ApplyWithoutOwnerRef(pc)
			} else {
				planResult.Apply(pc)
			}
		}

		// The base model artifact may have been cached for services without
		// adapters, so it can lack the adapter disk this service mounts.
		aimadapter.PlanParentAdapterDisk(&planResult, service, obs.adapterDeps, obs.adapterState)

		if !obs.profileCacheReady {
			logger.V(1).Info("Profile cache not ready, deferring ISVC creation", "profile", obs.profileName)
			return planResult
		}
	}

	isvcExists := obs.inferenceService.OK() && obs.inferenceService.Value != nil
	if obs.servesLLM {
		isvcExists = obs.llmInferenceService.OK() && obs.llmInferenceService.Value != nil
	}
	deferInferenceService := planProfileRuntimeMaterialization(&planResult, obs, logger)
	if deferInferenceService && !isvcExists {
		// Preserve initial creation ordering: a route or scaler targeting an
		// absent workload only creates transient backend/target errors. Existing
		// services continue below so their independent resources still converge
		// while the running ISVC waits for fresh profile projection content.
		return planResult
	}

	// Adapter staging (v1alpha2 spec.adapters). Adapters load dynamically, so the
	// ISVC is never gated on downloads: we ensure the per-service subtree exists
	// and stage adapters asynchronously (the aim-runtime hot-loads each as it
	// lands). ISVC *creation* is gated only on the subtree being mountable
	// (config valid + adapter disk resolved + subtree dir present); a config error
	// keeps the ISVC from being created and surfaces via getAdaptersHealth. Once
	// the ISVC exists, adapter add/remove never blocks its updates.
	// Run the adapter engine while adapters are declared OR still being reclaimed
	// (a removal — including dropping the last adapter — drives its prune Job to
	// completion via status-carried Deleting entries).
	if aimadapter.IsActive(service) {
		aimadapter.Plan(
			&planResult,
			service,
			obs.adapterDeps,
			obs.adapterState,
			obs.mergedRuntimeConfig.Value,
			obs.additionalCABundle.Value != nil,
		)
	}
	// ISVC creation is gated whenever the service needs the adapter disk —
	// adapters declared, or dynamic mode (which mounts even at zero adapters) —
	// because the read-only subPath mount requires the subtree directory to exist
	// before the pod starts (the aim-runtime errors on a missing subPath). This
	// gate is on the subtree being mountable, never on downloads.
	if service.Spec.AdaptersEnabled() {
		if !isvcExists && !obs.adapterState.Ready {
			logger.V(1).Info("Adapter subtree not mountable yet; deferring ISVC creation",
				"configErr", obs.adapterState.ConfigErr,
				"adapterDiskPVC", obs.adapterState.AdapterDiskPVC,
				"subtreeReady", obs.adapterState.SubtreeReady)
			return planResult
		}
	}

	// The namespaced ServingRuntime and ConfigMap were preflighted above. The
	// referenced KServe ServingRuntime carries the colocated profile ConfigMap,
	// so the InferenceService does not duplicate the volume or mount on its
	// predictor overlay.

	// 3. Plan the metrics collector sidecar config before the serving
	// workload, which waits for it if it does not exist yet.
	if planOTelCollector(&planResult, service, obs, isvcExists) {
		logger.V(1).Info("Waiting for the OpenTelemetryCollector before creating the serving workload",
			"collector", obs.otelCollectorName)
		return planResult
	}

	// 4. Plan the serving workload: the LLMInferenceService or the
	// InferenceService.
	planServingWorkload(&planResult, service, obs, deferInferenceService, isvcExists, logger)
	planStaleChildCleanup(&planResult, obs, logger)

	// 5. Plan the HTTPRoute if routing is enabled on the merged AIMRuntimeConfig.
	if route := planServiceHTTPRoute(ctx, service, obs); route != nil {
		planResult.Apply(route)
	}

	// 6. Plan the KEDA ScaledObject. effectiveResources is nil until the
	// profile is Ready, in which case PlanScaledObject falls back to its flat
	// cooldown default and the next reconcile re-plans idempotently.
	effectiveResources := resolveEffectiveResourcesFromProfile(service, obs.resolvedProfileSpec, obs.resolvedProfileStatus)
	for _, obj := range planAutoscaling(ctx, service, obs, effectiveResources) {
		planResult.Apply(obj)
	}
	planStaleAutoscalingCleanup(&planResult, obs, logger)

	return planResult
}

// planServingWorkload plans the workload that serves the profile. An
// LLMInferenceService-served service gets its LLMInferenceService. Otherwise
// the InferenceService is planned; when the service needs the adapter disk,
// the service's adapter subtree is mounted read-only at /adapters (present
// even at zero adapters in dynamic mode, so add/remove never restarts the
// pod).
func planServingWorkload(
	planResult *controllerutils.PlanResult,
	service *aimv1alpha2.AIMService,
	obs ServiceObservation,
	deferInferenceService, isvcExists bool,
	logger logr.Logger,
) {
	if deferInferenceService {
		return
	}
	if obs.servesLLM {
		planLLMInferenceService(planResult, service, obs, isvcExists, logger)
		return
	}
	if shouldPreserveMigratedInferenceService(service, obs) {
		logger.V(1).Info(
			"Preserving legacy InferenceService for generation- and UID-pinned no-rollout migration",
			"generation", service.Generation,
			"inferenceServiceUID", service.Annotations[constants.AnnotationMigrationPreserveInferenceServiceUID],
		)
		return
	}

	isvc := buildInferenceServiceFromProfile(service, obs)
	if isvc == nil {
		return
	}
	if aimadapter.PreserveExistingMount(service, obs.adapterState) && isvcExists {
		// Preserve the current mount while the next PVC generation is unknown
		// or its service subtree has not finished synchronizing.
		logger.V(1).Info("Adapter disk binding not mountable yet; preserving running ISVC adapter wiring")
		planResult.RequestRequeueAfter(5 * time.Second)
		return
	}
	if service.Spec.AdaptersEnabled() {
		aimadapter.AddVolumeMount(
			isvc,
			service,
			obs.adapterState.MountedAdapterDiskPVC(),
			obs.adapterState.MaxRank,
		)
	}
	if obs.desiredClaimTemplate != nil && !obs.claimTemplateExists(obs.desiredClaimTemplate.Name) {
		planResult.Apply(obs.desiredClaimTemplate)
	}
	planResult.Apply(isvc)
	planStaleClaimTemplateCleanup(planResult, obs)
}

func shouldPreserveMigratedInferenceService(
	service *aimv1alpha2.AIMService,
	obs ServiceObservation,
) bool {
	return migrationPreservationPinActive(service) &&
		validateActiveMigrationPreservation(service, obs.inferenceService) == nil
}

func migrationPreservationPinActive(service *aimv1alpha2.AIMService) bool {
	return service != nil &&
		service.Annotations[constants.AnnotationMigrationPreserveInferenceServiceGeneration] ==
			strconv.FormatInt(service.Generation, 10)
}

func validateActiveMigrationPreservation(
	service *aimv1alpha2.AIMService,
	inferenceService controllerutils.FetchResult[*servingv1beta1.InferenceService],
) error {
	expectedUID := service.Annotations[constants.AnnotationMigrationPreserveInferenceServiceUID]
	if expectedUID == "" {
		return fmt.Errorf(
			"active migration preservation requires annotation %q to contain the captured InferenceService UID",
			constants.AnnotationMigrationPreserveInferenceServiceUID,
		)
	}
	if inferenceService.Value == nil {
		if inferenceService.Error != nil && !inferenceService.IsNotFound() {
			return fmt.Errorf("active migration preservation cannot observe the captured InferenceService: %w", inferenceService.Error)
		}
		return fmt.Errorf(
			"active migration preservation requires InferenceService UID %q to exist; restore it or update the AIMService spec to expire the pin",
			expectedUID,
		)
	}
	if inferenceService.Value.DeletionTimestamp != nil {
		return fmt.Errorf("active migration preservation requires the captured InferenceService to be non-terminating")
	}
	if string(inferenceService.Value.UID) != expectedUID {
		return fmt.Errorf(
			"active migration preservation expected InferenceService UID %q, observed %q; restore the captured object or update the AIMService spec to expire the pin",
			expectedUID,
			inferenceService.Value.UID,
		)
	}
	labels := inferenceService.Value.Labels
	if labels[constants.LabelTemplate] == "" {
		return fmt.Errorf("active migration preservation requires the captured InferenceService to have a nonempty legacy template label")
	}
	if labels[constants.LabelProfile] != "" {
		return fmt.Errorf("active migration preservation requires the captured InferenceService to have no profile label")
	}
	return nil
}

// planLegacyProfileConfigMapCleanup queues the legacy inline-predictor
// service-owned profile ConfigMap (<service>-profile-<hash>) for deletion only
// after the observed InferenceService has safely transitioned away from it.
// Before the ServingRuntime-reference rewrite an AIMService built its own
// profile ConfigMap; the referenced KServe ServingRuntime now carries the
// colocated one. The old ConfigMap is deleted only when ALL of the following
// hold, so a coincidentally-named user ConfigMap or an active dependency is
// never touched:
//   - it exists (fetched by the deterministic legacy name — the name shape), and
//   - it is owner-ref'd by THIS AIMService (UID match), and
//   - it carries AIM Engine's managed-by label.
//   - the observed InferenceService was fetched successfully and exists,
//   - its status is current and Ready=True, and
//   - none of its predictor volumes reference this ConfigMap.
//
// The delete is idempotent: the framework ignores NotFound, so once the object
// is gone the next reconcile observes IsNotFound and queues nothing.
func planLegacyProfileConfigMapCleanup(plan *controllerutils.PlanResult, obs ServiceObservation, logger logr.Logger) {
	configMap := obs.legacyProfileConfigMap.Value
	if configMap == nil {
		return
	}
	if !serviceOwnsConfigMap(configMap, obs.service) {
		return
	}
	if configMap.Labels[constants.LabelK8sManagedBy] != constants.LabelValueManagedBy {
		return
	}
	if !v1alpha1service.InferenceServiceReady(obs.inferenceService) {
		return
	}
	for _, volume := range obs.inferenceService.Value.Spec.Predictor.Volumes {
		if volume.ConfigMap != nil && volume.ConfigMap.Name == configMap.Name {
			return
		}
	}

	logger.V(1).Info("garbage-collecting orphaned legacy profile ConfigMap",
		"configMap", configMap.Name, "service", obs.service.Name)
	plan.Delete(configMap)
}

// planStaleChildCleanup deletes the Dedicated AIMProfileCaches and overlay
// AIMProfiles this service created for an AIMProfile other than the current
// one. It waits until the workload serves the current AIMProfile and neither
// the workload nor any of its pods is labeled with that AIMProfile, because
// those pods mount its cache PVC and its profile ConfigMap, and going back to
// it before the new revision serves would download its weights again.
func planStaleChildCleanup(plan *controllerutils.PlanResult, obs ServiceObservation, logger logr.Logger) {
	caches, overlays := obs.serviceProfileCaches, obs.serviceOverlayProfiles
	if caches.HasError() || overlays.HasError() || caches.Value == nil || overlays.Value == nil {
		return
	}
	inUse, settled := workloadProfilesInUse(obs)
	if !settled {
		return
	}
	stale := func(child client.Object, profileName string) bool {
		label, _ := utils.SanitizeLabelValue(profileName)
		return profileName != obs.profileName && !inUse[label] && metav1.IsControlledBy(child, obs.service)
	}
	for i := range caches.Value.Items {
		if cache := &caches.Value.Items[i]; stale(cache, cache.Spec.ProfileName) {
			logger.Info("Deleting the AIMProfileCache of a previous AIMProfile", "profileCache", cache.Name)
			plan.Delete(cache)
		}
	}
	for i := range overlays.Value.Items {
		if overlay := &overlays.Value.Items[i]; stale(overlay, overlay.Name) {
			logger.Info("Deleting the overlay AIMProfile of a previous AIMProfile", "profile", overlay.Name)
			plan.Delete(overlay)
		}
	}
}

// workloadProfilesInUse returns the AIMProfile labels of the serving workload
// and its pods. It reports false until the workload serves the current
// AIMProfile.
func workloadProfilesInUse(obs ServiceObservation) (map[string]bool, bool) {
	if obs.servesLLM {
		return llmWorkloadProfilesInUse(obs)
	}
	isvc, pods := obs.inferenceService.Value, obs.inferenceServicePods
	if isvc == nil || pods == nil || pods.HasError() || !predictorRolloutFinished(obs) {
		return nil, false
	}
	inUse := map[string]bool{isvc.Labels[constants.LabelProfile]: true}
	for _, pod := range pods.Value.Items {
		inUse[pod.Labels[constants.LabelProfile]] = true
	}
	return inUse, true
}

// llmWorkloadProfilesInUse is workloadProfilesInUse for an LLMInferenceService.
// The workload Deployment is not in the operator's cache, so the rollout is
// read from the pods: the LLMInferenceService is Ready for its generation and
// a ready pod serves the current AIMProfile. A pod without the AIMProfile
// label could use any AIMProfile, so it holds back the cleanup.
func llmWorkloadProfilesInUse(obs ServiceObservation) (map[string]bool, bool) {
	llmService, pods := obs.llmInferenceService.Value, obs.llmInferenceServicePods
	if llmService == nil || pods == nil || pods.HasError() || !llmInferenceServiceReady(obs.llmInferenceService) {
		return nil, false
	}
	current := llmService.Labels[constants.LabelProfile]
	inUse := map[string]bool{current: true}
	servesCurrent := false
	for i := range pods.Value.Items {
		pod := &pods.Value.Items[i]
		profile, labeled := pod.Labels[constants.LabelProfile]
		if !labeled {
			return nil, false
		}
		inUse[profile] = true
		if profile == current && pod.DeletionTimestamp == nil && podReady(pod) {
			servesCurrent = true
		}
	}
	return inUse, servesCurrent
}

func podReady(pod *corev1.Pod) bool {
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodReady {
			return cond.Status == corev1.ConditionTrue
		}
	}
	return false
}

// predictorRolloutFinished reports whether the observed InferenceService spec
// is fully rolled out: the InferenceService is Ready for its generation, and
// the predictor Deployment has observed its generation with every desired
// replica updated and available. A Deployment scaled to zero has proven
// nothing, so it never counts as finished.
func predictorRolloutFinished(obs ServiceObservation) bool {
	deployment := obs.predictorDeployment.Value
	if deployment == nil || !v1alpha1service.InferenceServiceReady(obs.inferenceService) {
		return false
	}
	desired, status := ptr.Deref(deployment.Spec.Replicas, 1), deployment.Status
	return desired > 0 && status.ObservedGeneration >= deployment.Generation &&
		status.Replicas == desired && status.UpdatedReplicas == desired && status.AvailableReplicas == desired
}

// serviceOwnsConfigMap reports whether the ConfigMap carries a controller-style
// owner reference back to the given AIMService, matched by UID so a
// delete-and-recreate of a same-named service can never adopt a stale orphan.
// A missing service UID (never the case for a live object) short-circuits to
// false so an empty-vs-empty UID comparison cannot yield a false positive.
func serviceOwnsConfigMap(configMap *corev1.ConfigMap, service *aimv1alpha2.AIMService) bool {
	if service.UID == "" {
		return false
	}
	for _, ref := range configMap.GetOwnerReferences() {
		if ref.Kind == "AIMService" && ref.UID == service.UID {
			return true
		}
	}
	return false
}

// DecorateStatus fills in profile-pipeline-specific status fields. Resolved
// references are only set when the upstream resource is Ready, so the
// operator can re-resolve them on the next reconcile until they become
// stable.
func (r *ProfileServiceReconciler) DecorateStatus(
	status *aimv1alpha1.AIMServiceStatus,
	cm *controllerutils.ConditionManager,
	obs ServiceObservation,
) {
	clearTemplateEraStatus(status, cm)
	setTemplateFieldsIgnoredCondition(cm, obs.service.Spec)
	status.ServingAPI = obs.servingAPI

	if obs.allocation.err == nil {
		status.AcceleratorAllocation = obs.allocation.mode
	}

	// Report-only: whether KEDA can read the scale-from-zero activation
	// trigger. Never gates readiness.
	v1alpha1service.SetActivationMetricCondition(
		cm,
		obs.service,
		obs.mergedRuntimeConfig.Value,
		obs.hpa,
		obs.workloadPodCount(),
	)
	setProfileContractCondition(cm, obs)
	setHostMemoryFloorCondition(cm, obs)
	deleteInapplicableLLMConditions(cm, obs)
	v1alpha1service.ClearRecoveredOTelCollectorCondition(cm, obs.service, obs.managesOTelCollector,
		obs.otelCollectorServed, obs.otelCollector, obs.workloadExists())
	v1alpha1service.SetPodMetricsForwardedCondition(cm, obs.service)
	v1alpha1service.ClearHPACondition(cm, obs.service)

	if obs.profileName != "" && obs.profileReadyForService() {
		status.ResolvedProfile = &aimv1alpha1.AIMResolvedReference{
			Name:  obs.profileName,
			Scope: obs.profileScope,
		}
		// Key off the resolved scope (set in ComposeState) rather than which
		// FetchResult happens to be populated, so cluster vs. namespace is a
		// single source of truth.
		switch obs.profileScope {
		case aimv1alpha1.AIMResolutionScopeNamespace:
			if obs.overlayProfile.OK() && obs.overlayProfile.Value != nil {
				status.ResolvedProfile.UID = obs.overlayProfile.Value.UID
				status.ResolvedProfile.Namespace = obs.overlayProfile.Value.Namespace
			} else if obs.desiredOverlayProfile == nil && obs.profile.OK() && obs.profile.Value != nil {
				status.ResolvedProfile.UID = obs.profile.Value.UID
				status.ResolvedProfile.Namespace = obs.profile.Value.Namespace
			}
		case aimv1alpha1.AIMResolutionScopeCluster:
			if obs.clusterProfile.OK() && obs.clusterProfile.Value != nil {
				status.ResolvedProfile.UID = obs.clusterProfile.Value.UID
			}
		}

		// Surface the model ID carried on the resolved profile so the Model
		// printcolumn on the AIMService matches what the AIM model-serving process
		// will serve.
		if obs.resolvedProfileSpec != nil && obs.resolvedProfileSpec.ModelId != "" {
			status.ResolvedModel = &aimv1alpha1.AIMResolvedReference{
				Name:  obs.resolvedProfileSpec.ModelId,
				Scope: obs.profileScope,
			}
		}
	}

	if obs.profileCache.Value != nil && obs.profileCache.Value.Status.Status == constants.AIMStatusReady {
		status.Cache = &aimv1alpha1.AIMServiceCacheStatus{
			ProfileCacheRef: &aimv1alpha1.AIMResolvedReference{
				Name:      obs.profileCache.Value.Name,
				Namespace: obs.profileCache.Value.Namespace,
				UID:       obs.profileCache.Value.UID,
			},
		}
	}

	if obs.httpRoute.Value != nil {
		status.Routing = &aimv1alpha1.AIMServiceRoutingStatus{}
	}

	if obs.runtimeStatus != nil {
		status.Runtime = obs.runtimeStatus
	}

	if aimadapter.IsActive(obs.service) {
		aimadapter.DecorateStatus(status, cm, obs.adapterState)
	} else if cm != nil {
		cm.Delete(aimv1alpha1.AIMServiceConditionAdapterLoadObserved)
	}
}

// fetchProfileCache resolves the AIMProfileCache the AIMService should consume,
// honouring the service's caching mode and reusing any existing Shared cache
// that already references the same profile (e.g. one materialised by the
// AIMProfile reconciler when the profile opts into caching via
// spec.caching.enabled).
//
// Shared mode: list AIMProfileCaches in the namespace whose
// spec.profileName matches the resolved profile and spec.mode is Shared, and
// pick the healthiest. This is what guarantees that a profile-driven cache and
// a service-driven cache cannot coexist for the same profile in the same
// namespace — one cache owns the downstream artifact, eliminating the
// watch-handler ambiguity that exists when two caches both create artifacts
// under the deterministic-by-weights name scheme.
//
// Dedicated mode: deterministic lookup by the per-service name. Dedicated is
// explicit per-service ownership, so we never reuse a Shared cache here.
//
// profileScope must match the scope the resolver settled on (Namespace or
// Cluster) so a namespace AIMProfile and a same-named cluster
// AIMClusterProfile in the same service namespace don't collide on a
// single cache. Empty scope is treated as Namespace for backwards
// compatibility with callers that haven't been updated.
func fetchProfileCache(
	ctx context.Context,
	c client.Client,
	service *aimv1alpha2.AIMService,
	profileName string,
	profileScope aimv1alpha1.AIMResolutionScope,
) controllerutils.FetchResult[*aimv1alpha2.AIMProfileCache] {
	if profileName == "" {
		return controllerutils.FetchResult[*aimv1alpha2.AIMProfileCache]{}
	}

	cachingMode := service.Spec.GetCachingMode()

	if cachingMode == aimv1alpha1.CachingModeDedicated {
		cacheName, err := GenerateProfileCacheName(
			profileName,
			service.Namespace,
			service.Name,
			string(service.UID),
			cachingMode,
			profileScope,
		)
		if err != nil {
			return controllerutils.FetchResult[*aimv1alpha2.AIMProfileCache]{Error: err}
		}

		return controllerutils.Fetch(ctx, c, client.ObjectKey{
			Namespace: service.Namespace,
			Name:      cacheName,
		}, &aimv1alpha2.AIMProfileCache{})
	}

	// Shared: search the namespace for any cache that already references this
	// profile in Shared mode and prefer the healthiest. ProfileScope must also
	// match so we don't reuse a cache that was created for a different scope's
	// same-named profile.
	cacheList := controllerutils.FetchList(ctx, c, &aimv1alpha2.AIMProfileCacheList{}, client.InNamespace(service.Namespace))
	if cacheList.Error != nil {
		return controllerutils.FetchResult[*aimv1alpha2.AIMProfileCache]{Error: cacheList.Error}
	}

	best := profilecache.SelectBestShared(cacheList.Value.Items, profileName, profileScope)
	if best == nil {
		// Return a not-found result so downstream callers (and the
		// component-health logic) treat this as "cache not yet created"
		// — same semantics as a deterministic-name Fetch that 404s.
		// Without this, FetchResult{} with both Value and Error nil would
		// trip getProfileCacheHealth's `OK() == true → Value != nil`
		// invariant and panic.
		gvk := schema.GroupResource{Group: aimv1alpha2.GroupVersion.Group, Resource: "aimprofilecaches"}
		return controllerutils.FetchResult[*aimv1alpha2.AIMProfileCache]{Error: apierrors.NewNotFound(gvk, profileName)}
	}
	return controllerutils.FetchResult[*aimv1alpha2.AIMProfileCache]{Value: best}
}

// planProfileCache builds the desired AIMProfileCache for the resolved profile
// when the profile actually carries model sources. Caching mode is honored
// here, and the caller is responsible for routing the result through Apply vs
// ApplyWithoutOwnerRef based on the same mode (see PlanResources) so Shared
// caches persist independently of any one service.
func planProfileCache(
	service *aimv1alpha2.AIMService,
	obs ServiceObservation,
) *aimv1alpha2.AIMProfileCache {
	if obs.profileCache.Value != nil {
		return nil
	}

	if obs.resolvedProfileSpec == nil || len(obs.resolvedProfileSpec.ModelSources) == 0 {
		return nil
	}

	cachingMode := service.Spec.GetCachingMode()
	// A stale Shared cache already exists; applying the service's spec onto it
	// would overwrite the edit it has yet to process, and Shared services with
	// differing caching env or storage class would keep rewriting each other.
	var stale *profilecache.StatusStaleError
	if cachingMode != aimv1alpha1.CachingModeDedicated && errors.As(obs.runtimeProfileCache.Error, &stale) {
		return nil
	}
	cacheName, err := GenerateProfileCacheName(
		obs.profileName,
		service.Namespace,
		service.Name,
		string(service.UID),
		cachingMode,
		obs.profileScope,
	)
	if err != nil {
		return nil
	}

	serviceLabelValue, _ := utils.SanitizeLabelValue(service.Name)

	// Download-auth env, merged in increasing precedence:
	//  1. profile caching.env  - from the fetched namespace AIMProfile. For an
	//     overlay that is the seed profile, as obs.profile is not switched to
	//     the overlay; the overlay AIMProfile itself has no caching field.
	//     Cluster profiles have no caching field either.
	//  2. service caching.env  - scope-agnostic, per-service. This is the
	//     only per-service path for cluster profiles.
	// Service wins on conflicting names. Empty leaves the profile cache
	// controller on its own defaults.
	var cacheEnv []corev1.EnvVar
	if obs.profile.Value != nil && obs.profile.Value.Spec.Caching != nil && len(obs.profile.Value.Spec.Caching.Env) > 0 {
		cacheEnv = utils.MergeEnvVars(cacheEnv, obs.profile.Value.Spec.Caching.Env)
	}
	if service.Spec.Caching != nil && len(service.Spec.Caching.Env) > 0 {
		cacheEnv = utils.MergeEnvVars(cacheEnv, service.Spec.Caching.Env)
	}

	storageClassName := ""
	if service.Spec.Storage != nil && service.Spec.Storage.DefaultStorageClassName != nil {
		storageClassName = *service.Spec.Storage.DefaultStorageClassName
	}

	return &aimv1alpha2.AIMProfileCache{
		TypeMeta: metav1.TypeMeta{
			APIVersion: aimv1alpha2.GroupVersion.String(),
			Kind:       "AIMProfileCache",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      cacheName,
			Namespace: service.Namespace,
			Labels: map[string]string{
				constants.LabelService: serviceLabelValue,
			},
		},
		Spec: aimv1alpha2.AIMProfileCacheSpec{
			ProfileName:      obs.profileName,
			ProfileScope:     obs.profileScope,
			StorageClassName: storageClassName,
			Mode:             profileCacheModeFor(cachingMode),
			Env:              cacheEnv,
			RuntimeConfigRef: service.Spec.RuntimeConfigRef,
		},
	}
}

// profileCacheModeFor maps the canonical AIMService caching mode (Shared or
// Dedicated, with legacy aliases already collapsed by GetCachingMode) onto
// the AIMProfileCache mode enum.
func profileCacheModeFor(cachingMode aimv1alpha1.AIMCachingMode) aimv1alpha2.AIMProfileCacheMode {
	if cachingMode == aimv1alpha1.CachingModeDedicated {
		return aimv1alpha2.ProfileCacheModeDedicated
	}
	return aimv1alpha2.ProfileCacheModeShared
}

// GenerateProfileCacheName creates a deterministic name for an AIMProfileCache.
// The name encodes the Shared/Dedicated identity model:
//
//   - Shared (default): name is derived from (profileName) hashed against
//     (namespace+"|"+profileScope, profileName). Two services in the same
//     namespace pointing at the same profile (same scope) converge on the
//     same cache and reuse it; same-named namespace and cluster profiles
//     get distinct caches because profileScope contributes to the hash. The
//     profile name is also included in the hash so two long profile names
//     that share a prefix do not collide on the same cache resource after
//     truncation.
//   - Dedicated: name is derived from (profileName, serviceName) hashed
//     against the service UID and profileScope. This keeps the visible
//     name readable while guaranteeing uniqueness across delete-and-recreate
//     of the same service name. Per-service-instance caches.
//
// serviceName / serviceUID are ignored for Shared mode and may be empty.
// profileScope must match the scope the resolver produced (Namespace or
// Cluster) so cache identity tracks the chosen profile.
func GenerateProfileCacheName(
	profileName, namespace, serviceName, serviceUID string,
	cachingMode aimv1alpha1.AIMCachingMode,
	profileScope aimv1alpha1.AIMResolutionScope,
) (string, error) {
	scope := string(profileScope)
	if scope == "" {
		// Treat empty as Namespace to keep cache names stable for
		// callers (tests, legacy migrations) that don't yet specify a
		// scope and would otherwise rotate cache identity.
		scope = string(aimv1alpha1.AIMResolutionScopeNamespace)
	}
	if cachingMode == aimv1alpha1.CachingModeDedicated {
		return utils.GenerateDerivedName(
			[]string{profileName, serviceName, "cache"},
			utils.WithHashSource(serviceUID+"|"+scope),
		)
	}
	return utils.GenerateDerivedName(
		[]string{profileName, "cache"},
		utils.WithHashSource(namespace+"|"+scope, profileName),
	)
}
