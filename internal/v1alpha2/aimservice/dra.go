// MIT License
//
// Copyright (c) 2026 Advanced Micro Devices, Inc.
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
	"time"

	kservev1alpha1 "github.com/kserve/kserve/pkg/apis/serving/v1alpha1"
	servingv1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimprofile"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/serving"
)

// draClaimName names the GPU claim in the pod spec and its device request.
const draClaimName = "gpus"

// allocationSwitchDelay is how long Auto keeps a running service's mode after
// that mode has no node left, before it moves the service to the other mode.
// It rides out a device plugin or DRA driver restart, during which a node
// briefly reports no GPUs: a move would stick, because a service keeps a mode
// that has nodes.
const allocationSwitchDelay = 2 * time.Minute

// allocationDecision is how a service's inference pods request GPUs.
type allocationDecision struct {
	// mode is DRA or DevicePlugin; empty when the profile needs no GPUs.
	mode aimv1alpha1.AcceleratorAllocationMode
	// err is set when the requested mode cannot serve the profile at all.
	err error
	// heldByPods is set when Auto keeps a mode without nodes because pods of
	// the service still hold GPUs through it.
	heldByPods bool
	// switchAt is set when Auto keeps a mode without nodes until
	// allocationSwitchDelay has passed, and is when the service moves.
	switchAt *metav1.Time
	// draSupported is set when the service can use DRA allocation with this
	// profile.
	draSupported bool
}

func (d allocationDecision) dra() bool {
	return d.mode == aimv1alpha1.AcceleratorAllocationDRA
}

// requestedAllocationMode is the service's mode, else the runtime config's,
// else Auto. fromService reports whether the service set it.
func requestedAllocationMode(
	service *aimv1alpha2.AIMService,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
) (mode aimv1alpha1.AcceleratorAllocationMode, fromService bool) {
	if service.Spec.AcceleratorAllocation != nil && service.Spec.AcceleratorAllocation.Mode != "" {
		return service.Spec.AcceleratorAllocation.Mode, true
	}
	if runtimeConfig != nil && runtimeConfig.AcceleratorAllocation != nil && runtimeConfig.AcceleratorAllocation.Mode != "" {
		return runtimeConfig.AcceleratorAllocation.Mode, false
	}
	return aimv1alpha1.AcceleratorAllocationAuto, false
}

// allocationInput is what the allocation mode of a service depends on.
type allocationInput struct {
	service   *aimv1alpha2.AIMService
	servesLLM bool
	// profileName and spec are the profile the service runs: its overlay
	// profile when it sets profileOverrides.
	profileName string
	spec        *aimv1alpha2.AIMProfileSpecCommon
	// nodes are the matching-node counts for the service's resources; nil
	// when they are not known yet.
	nodes *aimv1alpha2.AIMProfileMatchingNodes
	// existing is the service's InferenceService, if it has one.
	existing *servingv1beta1.InferenceService
	// pods are the predictor pods of existing; nil when they could not be
	// listed.
	pods          *corev1.PodList
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon
	// noNodesSince is when the service started reporting that its mode has
	// no node; nil when it doesn't report that.
	noNodesSince *metav1.Time
	now          time.Time
}

// switchAt is when Auto moves a service whose mode has no node to mode to:
// allocationSwitchDelay after the service started reporting it, or nil when
// the move is due. A service whose status already records mode to has
// decided to move; it moves on without waiting again, although its
// ProfileReady condition no longer reports NoNodesForAllocation once to has
// nodes, until its InferenceService has rolled out with the new mode.
func (in allocationInput) switchAt(to aimv1alpha1.AcceleratorAllocationMode) *metav1.Time {
	if in.service != nil && in.service.Status.AcceleratorAllocation == to {
		return nil
	}
	since := in.now
	if in.noNodesSince != nil {
		since = in.noNodesSince.Time
	}
	if at := since.Add(allocationSwitchDelay); in.now.Before(at) {
		return &metav1.Time{Time: at}
	}
	return nil
}

// decideAllocation resolves the allocation mode of a service with a GPU
// profile. A mode the service sets is used as is. A DRA mode inherited from a
// runtime config applies only to services that can use DRA; the others keep
// the device plugin.
//
// Auto uses DRA only when no device-plugin node fits: device-plugin GPUs
// count against amd.com/gpu quotas and tolerate GPU taints through
// ExtendedResourceToleration. A running InferenceService of the same profile
// keeps its mode while that mode has nodes, or while neither mode has any,
// so adding DRA nodes never restarts a running service. It also keeps its
// mode while one of its pods still holds GPUs through it: the device plugin
// and the DRA driver don't see each other's allocations, so the new pods
// could get the GPUs the old pods still use. Without such pods, for example
// when scaled to zero, it keeps its mode until the mode has had no node for
// allocationSwitchDelay, and doesn't wait again while it moves.
//
// Services served as an LLMInferenceService use the device plugin: the
// LLMInferenceServiceConfig projection requests amd.com/gpu. So do services
// that request amd.com/gpu in spec.resources.
//
// A GPU profile without an accelerator requirement (no vendor, model, count
// or accelerator request) gets no mode: node matching doesn't count nodes per
// mode for it, and it deploys with its resources as they are.
func decideAllocation(in allocationInput) allocationDecision {
	spec := in.spec
	if spec == nil || spec.AcceleratorType != aimv1alpha1.AcceleratorTypeGPU {
		return allocationDecision{}
	}
	if !aimprofile.HasProfileAcceleratorRequirement(*spec) {
		if mode, fromService := requestedAllocationMode(in.service, in.runtimeConfig); fromService &&
			mode == aimv1alpha1.AcceleratorAllocationDRA {
			return allocationDecision{
				mode: aimv1alpha1.AcceleratorAllocationDRA,
				err: fmt.Errorf("acceleratorAllocation.mode DRA needs a profile with an accelerator requirement; "+
					"profile %q sets no accelerator vendor, model or count", in.profileName),
			}
		}
		return allocationDecision{}
	}
	amd := spec.AcceleratorVendor == "" || spec.AcceleratorVendor == aimv1alpha1.AcceleratorVendorAMD
	requestsGPU := in.service != nil && requestsDevicePluginGPU(in.service.Spec.Resources)
	draSupported := amd && !in.servesLLM && !requestsGPU
	dp := allocationDecision{mode: aimv1alpha1.AcceleratorAllocationDevicePlugin, draSupported: draSupported}
	dra := allocationDecision{mode: aimv1alpha1.AcceleratorAllocationDRA, draSupported: draSupported}

	mode, fromService := requestedAllocationMode(in.service, in.runtimeConfig)
	switch mode {
	case aimv1alpha1.AcceleratorAllocationDevicePlugin:
		return dp
	case aimv1alpha1.AcceleratorAllocationDRA:
		if draSupported {
			return dra
		}
		if !fromService {
			return dp
		}
		switch {
		case requestsGPU:
			dra.err = fmt.Errorf("spec.resources requests %s, but acceleratorAllocation.mode DRA allocates GPUs "+
				"through a ResourceClaim; remove the request or set the mode to DevicePlugin",
				constants.AMDGPUResourceName)
		case in.servesLLM:
			dra.err = errors.New("acceleratorAllocation.mode DRA is not supported for services with " +
				"spec.servingAPI LLMInferenceService; remove the mode, set it to DevicePlugin, or use " +
				"spec.servingAPI InferenceService")
		default:
			dra.err = fmt.Errorf("acceleratorAllocation.mode DRA needs an AMD GPU profile; profile %q targets %s GPUs",
				in.profileName, spec.AcceleratorVendor)
		}
		return dra
	}

	if !draSupported {
		return dp
	}
	nodesFor := func(d allocationDecision) int32 {
		if d.dra() {
			return in.nodes.DRA
		}
		return in.nodes.DevicePlugin
	}
	if in.existing != nil && inferenceServiceServesProfile(in.existing, in.profileName) {
		keep, other := dp, dra
		if inferenceServiceUsesDRA(in.existing) {
			keep, other = dra, dp
		}
		if in.nodes == nil || nodesFor(keep) > 0 || nodesFor(other) == 0 {
			return keep
		}
		if in.pods == nil || podsHoldGPUs(in.pods, keep.dra()) {
			keep.heldByPods = true
			return keep
		}
		if switchAt := in.switchAt(other.mode); switchAt != nil {
			keep.switchAt = switchAt
			return keep
		}
	}
	if in.nodes != nil && in.nodes.DevicePlugin == 0 && in.nodes.DRA > 0 {
		return dra
	}
	return dp
}

func inferenceServiceUsesDRA(isvc *servingv1beta1.InferenceService) bool {
	for _, claim := range isvc.Spec.Predictor.ResourceClaims {
		if claim.Name == draClaimName {
			return true
		}
	}
	return false
}

// podsHoldGPUs reports whether a pod that is bound to a node and has not
// stopped gets its GPUs through DRA (dra) or through the device plugin.
func podsHoldGPUs(pods *corev1.PodList, dra bool) bool {
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.Spec.NodeName == "" || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		if podUsesDRA(pod) == dra {
			return true
		}
	}
	return false
}

func podUsesDRA(pod *corev1.Pod) bool {
	for _, claim := range pod.Spec.ResourceClaims {
		if claim.Name == draClaimName {
			return true
		}
	}
	return false
}

// inferenceServiceServesProfile reports whether an InferenceService
// references one of the profile's ServingRuntimes. The name of a DRA runtime
// changes with the device request, so a DRA InferenceService is matched by
// the profile it records.
func inferenceServiceServesProfile(isvc *servingv1beta1.InferenceService, profileName string) bool {
	model := isvc.Spec.Predictor.Model
	if model == nil || model.Runtime == nil {
		return false
	}
	if inferenceServiceUsesDRA(isvc) {
		return isvc.Annotations[constants.AnnotationRuntimeProfile] == profileName
	}
	return *model.Runtime == serving.RuntimeName(profileName)
}

// allocationAvailable reports whether a Ready profile has nodes for the
// decided allocation mode. A profile status written before the breakdown
// existed made a profile Ready only through device-plugin nodes.
func allocationAvailable(decision allocationDecision, status *aimv1alpha2.AIMProfileStatus) bool {
	byAllocation := status.MatchingNodesByAllocation
	if byAllocation == nil {
		return !decision.dra()
	}
	if decision.dra() {
		return byAllocation.DRA > 0
	}
	return byAllocation.DevicePlugin > 0
}

// noNodesForAllocationMessage explains why a ready profile cannot serve the
// service with its allocation mode, pointing to the mode that would.
// byAllocation counts the nodes that fit the service resource override when
// resourceOverride is set, else the profile's nodes.
func noNodesForAllocationMessage(
	profileName string,
	decision allocationDecision,
	byAllocation *aimv1alpha2.AIMProfileMatchingNodes,
	resourceOverride bool,
) string {
	var devicePlugin, dra int32
	if byAllocation != nil {
		devicePlugin, dra = byAllocation.DevicePlugin, byAllocation.DRA
	}
	with := ""
	if resourceOverride {
		with = "the service resource override and "
	}
	message := fmt.Sprintf("No node can serve profile %s with %s%s allocation (device-plugin nodes: %d, DRA nodes: %d)",
		profileName, with, decision.mode, devicePlugin, dra)
	other := aimv1alpha1.AcceleratorAllocationDRA
	if decision.dra() {
		other = aimv1alpha1.AcceleratorAllocationDevicePlugin
	}
	switch {
	case decision.heldByPods:
		message += fmt.Sprintf("; the service moves to %s allocation once its %s pods have stopped, "+
			"because the other allocator could hand out the GPUs they hold", other, decision.mode)
	case decision.switchAt != nil:
		message += fmt.Sprintf("; the service moves to %s allocation at %s unless a %s node can serve it by then",
			other, decision.switchAt.UTC().Format(time.RFC3339), decision.mode)
	case decision.dra() && devicePlugin > 0:
		message += "; set acceleratorAllocation.mode to DevicePlugin to use the device-plugin nodes"
	case !decision.dra() && dra > 0 && decision.draSupported:
		message += "; set acceleratorAllocation.mode to DRA to use the DRA nodes"
	}
	return message
}

// buildResourceClaimTemplate returns the service's ResourceClaimTemplate for
// a DRA device request. A template's spec cannot change, so its name carries
// a hash of the service name and the request: a different request needs a
// new template, and the InferenceService's pod template then rolls out. The
// hash leaves out the CEL text, so an operator upgrade that only rewrites the
// selector keeps existing templates and running pods.
func buildResourceClaimTemplate(
	service *aimv1alpha2.AIMService,
	request aimprofile.DRAClaimRequest,
) (*resourcev1.ResourceClaimTemplate, error) {
	deviceClassName := constants.AMDGPUDRADriverName
	name, err := utils.GenerateDerivedName(
		[]string{service.Name, draClaimName},
		utils.WithHashSource(service.Name, deviceClassName, request.Count, request.Model, request.Partitioning),
		utils.WithMaxLength(utils.MaxKubernetesNameLength),
	)
	if err != nil {
		return nil, fmt.Errorf("generate ResourceClaimTemplate name: %w", err)
	}

	claim := resourcev1.DeviceClaim{
		Requests: []resourcev1.DeviceRequest{{
			Name: draClaimName,
			Exactly: &resourcev1.ExactDeviceRequest{
				DeviceClassName: deviceClassName,
				AllocationMode:  resourcev1.DeviceAllocationModeExactCount,
				Count:           request.Count,
				Selectors: []resourcev1.DeviceSelector{{
					CEL: &resourcev1.CELDeviceSelector{Expression: request.Selector},
				}},
			},
		}},
	}
	if request.Count > 1 {
		// Tensor parallelism needs every GPU of the claim to be the same model.
		claim.Constraints = []resourcev1.DeviceConstraint{{
			Requests:       []string{draClaimName},
			MatchAttribute: ptr.To(resourcev1.FullyQualifiedName(constants.AMDGPUDRADriverName + "/deviceID")),
		}}
	}

	serviceLabel, _ := utils.SanitizeLabelValue(service.Name)
	return &resourcev1.ResourceClaimTemplate{
		TypeMeta: metav1.TypeMeta{APIVersion: resourcev1.SchemeGroupVersion.String(), Kind: "ResourceClaimTemplate"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: service.Namespace,
			Labels: map[string]string{
				constants.LabelK8sComponent: constants.ComponentInference,
				constants.LabelK8sManagedBy: constants.LabelValueManagedBy,
				constants.LabelService:      serviceLabel,
			},
		},
		Spec: resourcev1.ResourceClaimTemplateSpec{
			Spec: resourcev1.ResourceClaimSpec{Devices: claim},
		},
	}, nil
}

// fetchedProfileRuntime is a namespaced ServingRuntime projection and its
// ConfigMap, which share a name.
type fetchedProfileRuntime struct {
	name      string
	runtime   controllerutils.FetchResult[*kservev1alpha1.ServingRuntime]
	configMap controllerutils.FetchResult[*corev1.ConfigMap]
}

func fetchProfileRuntime(ctx context.Context, c client.Client, namespace, name string) fetchedProfileRuntime {
	key := client.ObjectKey{Namespace: namespace, Name: name}
	return fetchedProfileRuntime{
		name:      name,
		runtime:   controllerutils.Fetch(ctx, c, key, &kservev1alpha1.ServingRuntime{}),
		configMap: controllerutils.Fetch(ctx, c, key, &corev1.ConfigMap{}),
	}
}

// noNodesForAllocationSince is when the service's ProfileReady condition
// started reporting NoNodesForAllocation. The condition keeps its transition
// time while status and reason stay the same.
func noNodesForAllocationSince(service *aimv1alpha2.AIMService) *metav1.Time {
	cond := meta.FindStatusCondition(service.Status.Conditions, profileReadyCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse ||
		cond.Reason != aimv1alpha1.AIMServiceReasonNoNodesForAllocation {
		return nil
	}
	return &cond.LastTransitionTime
}

// decideServiceAllocation decides the allocation mode for the profile the
// service runs, after any profileOverrides overlay has been resolved. A DRA
// service uses the profile's DRA ServingRuntime projection.
func decideServiceAllocation(obs *ServiceObservation, now time.Time) {
	if obs.resolvedProfileSpec == nil {
		return
	}
	var nodes *aimv1alpha2.AIMProfileMatchingNodes
	switch {
	case obs.serviceResourceMatchEvaluated:
		nodes = obs.serviceResourceMatchByAllocation()
	case obs.resolvedProfileStatus != nil:
		nodes = obs.resolvedProfileStatus.MatchingNodesByAllocation
	}
	var existing *servingv1beta1.InferenceService
	if obs.inferenceService.OK() {
		existing = obs.inferenceService.Value
	}
	var pods *corev1.PodList
	if obs.inferenceServicePods != nil && obs.inferenceServicePods.OK() {
		pods = obs.inferenceServicePods.Value
	}
	obs.allocation = decideAllocation(allocationInput{
		service:       obs.service,
		servesLLM:     obs.servesLLM,
		profileName:   obs.profileName,
		spec:          obs.resolvedProfileSpec,
		nodes:         nodes,
		existing:      existing,
		pods:          pods,
		runtimeConfig: obs.mergedRuntimeConfig.Value,
		noNodesSince:  noNodesForAllocationSince(obs.service),
		now:           now,
	})

	if obs.allocation.dra() && obs.allocation.err == nil {
		obs.profileRuntimeName = obs.draRuntime.name
		obs.profileRuntime = obs.draRuntime.runtime
		obs.profileRuntimeConfigMap = obs.draRuntime.configMap
	}
}

// composeAllocation validates the allocation decision and, for DRA services,
// builds the ResourceClaimTemplate their pods claim GPUs from. Problems are
// reported through configErr.
func composeAllocation(obs *ServiceObservation) {
	if obs.configErr != nil || obs.resolvedProfileSpec == nil {
		return
	}
	if obs.allocation.err != nil {
		obs.configErr = obs.allocation.err
		return
	}
	if !obs.allocation.dra() {
		return
	}

	resources := obs.effectiveResources
	if resources == nil {
		resources = aimprofile.ResolveProfileResources(*obs.resolvedProfileSpec)
	}
	request, ok := aimprofile.NewDRAClaimRequest(*obs.resolvedProfileSpec, resources)
	if !ok {
		obs.configErr = fmt.Errorf(
			"profile %q cannot be served through DRA: no AMD GPU device IDs are known for accelerator model %q",
			obs.profileName, obs.resolvedProfileSpec.AcceleratorModel,
		)
		return
	}
	template, err := buildResourceClaimTemplate(obs.service, request)
	if err != nil {
		obs.configErr = err
		return
	}
	obs.desiredClaimTemplate = template
}

// planStaleClaimTemplateCleanup deletes the service's ResourceClaimTemplates
// other than the one its pods now claim from: those of earlier device
// requests, and all of them once the service no longer uses DRA. A pod's
// claim is created from its template, so a template is kept until the
// InferenceService no longer references it, its rollout has finished and no
// predictor pod references it: until then the old ReplicaSet can still
// recreate pods.
func planStaleClaimTemplateCleanup(plan *controllerutils.PlanResult, obs ServiceObservation) {
	if !obs.claimTemplates.OK() || len(obs.claimTemplates.Value) == 0 {
		return
	}
	desiredName := ""
	if obs.desiredClaimTemplate != nil {
		desiredName = obs.desiredClaimTemplate.Name
	}
	referenced := map[string]bool{}
	if isvc := obs.inferenceService.Value; isvc != nil {
		pods := obs.inferenceServicePods
		if pods == nil || !pods.OK() || pods.Value == nil ||
			inferenceServiceClaimTemplate(isvc) != desiredName || !predictorRolloutFinished(obs) {
			return
		}
		for i := range pods.Value.Items {
			for _, claim := range pods.Value.Items[i].Spec.ResourceClaims {
				referenced[ptr.Deref(claim.ResourceClaimTemplateName, "")] = true
			}
		}
	} else if !obs.inferenceService.IsNotFound() {
		return
	}
	for i := range obs.claimTemplates.Value {
		template := &obs.claimTemplates.Value[i]
		if template.Name != desiredName && !referenced[template.Name] {
			plan.Delete(template)
		}
	}
}

// claimTemplateExists reports whether the service already owns a
// ResourceClaimTemplate of this name. Its spec is immutable, so it is created
// once and not applied again.
func (obs *ServiceObservation) claimTemplateExists(name string) bool {
	for i := range obs.claimTemplates.Value {
		if obs.claimTemplates.Value[i].Name == name {
			return true
		}
	}
	return false
}

// inferenceServiceClaimTemplate is the ResourceClaimTemplate the predictor
// claims its GPUs from; empty when it uses the device plugin.
func inferenceServiceClaimTemplate(isvc *servingv1beta1.InferenceService) string {
	for _, claim := range isvc.Spec.Predictor.ResourceClaims {
		if claim.Name == draClaimName {
			return ptr.Deref(claim.ResourceClaimTemplateName, "")
		}
	}
	return ""
}

// fetchResourceClaimTemplates lists the ResourceClaimTemplates the service
// owns, so templates of earlier device requests can be removed.
func fetchResourceClaimTemplates(
	ctx context.Context,
	c client.Client,
	service *aimv1alpha2.AIMService,
) controllerutils.FetchResult[[]resourcev1.ResourceClaimTemplate] {
	serviceLabel, _ := utils.SanitizeLabelValue(service.Name)
	var list resourcev1.ResourceClaimTemplateList
	if err := c.List(ctx, &list,
		client.InNamespace(service.Namespace),
		client.MatchingLabels{constants.LabelService: serviceLabel},
	); err != nil {
		// A cluster without resource.k8s.io/v1 has no templates to clean up.
		if meta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) {
			return controllerutils.FetchResult[[]resourcev1.ResourceClaimTemplate]{}
		}
		return controllerutils.FetchResult[[]resourcev1.ResourceClaimTemplate]{Error: err}
	}
	owned := make([]resourcev1.ResourceClaimTemplate, 0, len(list.Items))
	for i := range list.Items {
		if metav1.IsControlledBy(&list.Items[i], service) {
			owned = append(owned, list.Items[i])
		}
	}
	return controllerutils.FetchResult[[]resourcev1.ResourceClaimTemplate]{Value: owned}
}

// applyDRAClaim makes the predictor request its GPUs through the service's
// ResourceClaimTemplate: a pod-level claim, consumed by the model container.
func applyDRAClaim(isvc *servingv1beta1.InferenceService, template *resourcev1.ResourceClaimTemplate) {
	isvc.Spec.Predictor.ResourceClaims = []corev1.PodResourceClaim{{
		Name:                      draClaimName,
		ResourceClaimTemplateName: ptr.To(template.Name),
	}}
	if isvc.Spec.Predictor.Model != nil {
		isvc.Spec.Predictor.Model.Resources.Claims = []corev1.ResourceClaim{{Name: draClaimName}}
	}
	// The ExtendedResourceToleration admission plugin adds this toleration to
	// pods that request amd.com/gpu. DRA pods don't request it, and the claim
	// already limits them to GPU nodes.
	gpuToleration := corev1.Toleration{
		Key:      constants.AMDGPUResourceName,
		Operator: corev1.TolerationOpExists,
		Effect:   corev1.TaintEffectNoSchedule,
	}
	for i := range isvc.Spec.Predictor.Tolerations {
		if isvc.Spec.Predictor.Tolerations[i].MatchToleration(&gpuToleration) {
			return
		}
	}
	isvc.Spec.Predictor.Tolerations = append(isvc.Spec.Predictor.Tolerations, gpuToleration)
}

// withoutDevicePluginGPU drops the AMD device-plugin GPU resource from a
// resource block, for services that request GPUs through DRA.
func withoutDevicePluginGPU(resources corev1.ResourceRequirements) corev1.ResourceRequirements {
	out := *resources.DeepCopy()
	delete(out.Requests, corev1.ResourceName(constants.AMDGPUResourceName))
	delete(out.Limits, corev1.ResourceName(constants.AMDGPUResourceName))
	return out
}

// requestsDevicePluginGPU reports whether a service's own resources name the
// AMD device-plugin GPU resource, which DRA services must not request.
func requestsDevicePluginGPU(resources *corev1.ResourceRequirements) bool {
	if resources == nil {
		return false
	}
	name := corev1.ResourceName(constants.AMDGPUResourceName)
	_, inRequests := resources.Requests[name]
	_, inLimits := resources.Limits[name]
	return inRequests || inLimits
}
