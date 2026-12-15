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
	"strings"
	"testing"
	"time"

	servingv1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	v1alpha1service "github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimservice"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimprofile"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/serving"
)

func withAllocationMode(mode aimv1alpha1.AcceleratorAllocationMode) *aimv1alpha1.AIMAcceleratorAllocationConfig {
	return &aimv1alpha1.AIMAcceleratorAllocationConfig{Mode: mode}
}

func profileStatusWith(devicePlugin, dra int32) *aimv1alpha2.AIMProfileStatus {
	return &aimv1alpha2.AIMProfileStatus{
		Status:                    constants.AIMStatusReady,
		MatchingNodes:             devicePlugin + dra,
		MatchingNodesByAllocation: &aimv1alpha2.AIMProfileMatchingNodes{DevicePlugin: devicePlugin, DRA: dra},
	}
}

func TestDecideAllocation(t *testing.T) {
	amd := sampleProfileSpec()
	nvidia := sampleProfileSpec()
	nvidia.AcceleratorVendor = aimv1alpha1.AcceleratorVendorNVIDIA
	cpu := sampleProfileSpec()
	cpu.AcceleratorType = aimv1alpha1.AcceleratorTypeCPU
	unconstrained := sampleProfileSpec()
	unconstrained.AcceleratorModel = ""
	unconstrained.AcceleratorCount = 0
	unconstrained.Resources = &corev1.ResourceRequirements{
		Limits: corev1.ResourceList{corev1.ResourceName(constants.AMDGPUResourceName): resource.MustParse("1")},
	}
	running := func(profile string, dra bool, spec *aimv1alpha2.AIMProfileSpecCommon) *servingv1beta1.InferenceService {
		isvc := &servingv1beta1.InferenceService{}
		isvc.Annotations = map[string]string{constants.AnnotationRuntimeProfile: profile}
		runtime := serving.RuntimeName(profile)
		if dra {
			runtime = serving.DRARuntimeName(profile, *spec)
			isvc.Spec.Predictor.ResourceClaims = []corev1.PodResourceClaim{{Name: draClaimName}}
		}
		isvc.Spec.Predictor.Model = &servingv1beta1.ModelSpec{Runtime: ptr.To(runtime)}
		return isvc
	}
	twoGPUs := sampleProfileSpec()
	twoGPUs.AcceleratorCount = 2
	devicePluginISVC := running("profile", false, amd)
	draISVC := running("profile", true, amd)
	earlierRequestISVC := running("profile", true, twoGPUs)
	otherProfileISVC := running("other-profile", false, amd)
	otherProfileDRAISVC := running("other-profile", true, amd)
	pods := func(nodeName string, phase corev1.PodPhase, dra bool) *corev1.PodList {
		pod := corev1.Pod{}
		pod.Spec.NodeName = nodeName
		pod.Status.Phase = phase
		if dra {
			pod.Spec.ResourceClaims = []corev1.PodResourceClaim{{Name: draClaimName}}
		}
		return &corev1.PodList{Items: []corev1.Pod{pod}}
	}
	gpuResources := &corev1.ResourceRequirements{
		Limits: corev1.ResourceList{corev1.ResourceName(constants.AMDGPUResourceName): resource.MustParse("2")},
	}

	tests := []struct {
		name        string
		serviceMode aimv1alpha1.AcceleratorAllocationMode
		runtimeMode aimv1alpha1.AcceleratorAllocationMode
		spec        *aimv1alpha2.AIMProfileSpecCommon
		status      *aimv1alpha2.AIMProfileStatus
		existing    *servingv1beta1.InferenceService
		// pods default to an empty list; podsUnknown passes nil.
		pods        *corev1.PodList
		podsUnknown bool
		servesLLM   bool
		resources   *corev1.ResourceRequirements
		// noNodesFor is how long the service has reported that its mode has
		// no node; zero when it doesn't report that.
		noNodesFor time.Duration
		// decided is the mode the service's status records.
		decided  aimv1alpha1.AcceleratorAllocationMode
		want     aimv1alpha1.AcceleratorAllocationMode
		wantHeld bool
		// wantSwitchIn is how long Auto keeps the mode before it moves the
		// service; zero when it isn't waiting to move.
		wantSwitchIn  time.Duration
		wantErrSubstr string
	}{
		{name: "CPU profiles need no allocation", spec: cpu, status: profileStatusWith(1, 1), want: ""},
		{
			name: "GPU profiles without an accelerator requirement need no allocation", spec: unconstrained,
			status: profileStatusWith(0, 0), want: "",
		},
		{
			name: "a DRA runtime config doesn't apply to GPU profiles without an accelerator requirement",
			spec: unconstrained, runtimeMode: aimv1alpha1.AcceleratorAllocationDRA, status: profileStatusWith(0, 0), want: "",
		},
		{
			name: "the service's DRA mode needs an accelerator requirement", spec: unconstrained,
			serviceMode: aimv1alpha1.AcceleratorAllocationDRA, status: profileStatusWith(0, 0),
			want: aimv1alpha1.AcceleratorAllocationDRA, wantErrSubstr: "sets no accelerator vendor, model or count",
		},
		{name: "Auto prefers device-plugin nodes", spec: amd, status: profileStatusWith(1, 1), want: aimv1alpha1.AcceleratorAllocationDevicePlugin},
		{name: "Auto uses DRA when only DRA nodes match", spec: amd, status: profileStatusWith(0, 2), want: aimv1alpha1.AcceleratorAllocationDRA},
		{name: "Auto without DRA nodes", spec: amd, status: profileStatusWith(1, 0), want: aimv1alpha1.AcceleratorAllocationDevicePlugin},
		{name: "Auto without any matching node", spec: amd, status: profileStatusWith(0, 0), want: aimv1alpha1.AcceleratorAllocationDevicePlugin},
		{name: "Auto without node counts", spec: amd, status: &aimv1alpha2.AIMProfileStatus{}, want: aimv1alpha1.AcceleratorAllocationDevicePlugin},
		{
			name: "Auto keeps a running device-plugin service on the device plugin", spec: amd,
			status: profileStatusWith(1, 2), existing: devicePluginISVC, want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name: "Auto keeps a running DRA service on DRA", spec: amd,
			status: profileStatusWith(2, 1), existing: draISVC, want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto keeps a DRA service on DRA after its device request changed", spec: amd,
			status: profileStatusWith(2, 1), existing: earlierRequestISVC, want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "another profile's DRA InferenceService doesn't keep the mode", spec: amd,
			status: profileStatusWith(2, 1), existing: otherProfileDRAISVC, want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name: "Auto keeps the running mode while neither mode has nodes", spec: amd,
			status: profileStatusWith(0, 0), existing: draISVC, want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto keeps the running mode without node counts", spec: amd,
			status: &aimv1alpha2.AIMProfileStatus{}, existing: draISVC, want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto moves a DRA service whose DRA nodes are gone", spec: amd,
			status: profileStatusWith(2, 0), existing: draISVC, noNodesFor: allocationSwitchDelay,
			want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name: "Auto moves a device-plugin service whose device-plugin nodes are gone", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, noNodesFor: allocationSwitchDelay,
			want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto keeps the device plugin while a device-plugin pod holds GPUs", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, pods: pods("node-a", corev1.PodRunning, false),
			want: aimv1alpha1.AcceleratorAllocationDevicePlugin, wantHeld: true,
		},
		{
			name: "Auto keeps DRA while a DRA pod holds GPUs", spec: amd,
			status: profileStatusWith(2, 0), existing: draISVC, pods: pods("node-a", corev1.PodPending, true),
			want: aimv1alpha1.AcceleratorAllocationDRA, wantHeld: true,
		},
		{
			name: "Auto waits before moving a scaled-to-zero device-plugin service", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC,
			want: aimv1alpha1.AcceleratorAllocationDevicePlugin, wantSwitchIn: allocationSwitchDelay,
		},
		{
			name: "Auto waits before moving a scaled-to-zero DRA service", spec: amd,
			status: profileStatusWith(2, 0), existing: draISVC,
			want: aimv1alpha1.AcceleratorAllocationDRA, wantSwitchIn: allocationSwitchDelay,
		},
		{
			name: "Auto counts the wait from when the service first had no node", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, noNodesFor: time.Minute,
			want: aimv1alpha1.AcceleratorAllocationDevicePlugin, wantSwitchIn: allocationSwitchDelay - time.Minute,
		},
		{
			name: "Auto moves a scaled-to-zero service once its mode has had no node for the delay", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, noNodesFor: allocationSwitchDelay,
			want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto doesn't wait again while a service that decided to move rolls out", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, decided: aimv1alpha1.AcceleratorAllocationDRA,
			want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto keeps the device plugin while a pod holds GPUs, even after the delay", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, pods: pods("node-a", corev1.PodRunning, false),
			noNodesFor: 2 * allocationSwitchDelay, want: aimv1alpha1.AcceleratorAllocationDevicePlugin, wantHeld: true,
		},
		{
			name: "Auto keeps the running mode while its pods are unknown", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, podsUnknown: true,
			want: aimv1alpha1.AcceleratorAllocationDevicePlugin, wantHeld: true,
		},
		{
			name: "Auto moves past an unscheduled device-plugin pod", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, pods: pods("", corev1.PodPending, false),
			noNodesFor: allocationSwitchDelay,
			want:       aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto moves past a failed device-plugin pod", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, pods: pods("node-a", corev1.PodFailed, false),
			noNodesFor: allocationSwitchDelay,
			want:       aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto moves past pods of the other mode", spec: amd,
			status: profileStatusWith(0, 2), existing: devicePluginISVC, pods: pods("node-a", corev1.PodRunning, true),
			noNodesFor: allocationSwitchDelay,
			want:       aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto decides afresh for a service that moves to another profile", spec: amd,
			status: profileStatusWith(0, 2), existing: otherProfileISVC, want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{name: "Auto uses the device plugin for NVIDIA", spec: nvidia, status: profileStatusWith(1, 0), want: aimv1alpha1.AcceleratorAllocationDevicePlugin},
		{
			name: "explicit DevicePlugin", serviceMode: aimv1alpha1.AcceleratorAllocationDevicePlugin, spec: amd,
			status: profileStatusWith(0, 1), want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name: "explicit DRA without DRA nodes", serviceMode: aimv1alpha1.AcceleratorAllocationDRA, spec: amd,
			status: profileStatusWith(1, 0), existing: devicePluginISVC, want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "explicit DRA on an NVIDIA profile", serviceMode: aimv1alpha1.AcceleratorAllocationDRA, spec: nvidia,
			status: profileStatusWith(1, 0), want: aimv1alpha1.AcceleratorAllocationDRA, wantErrSubstr: "needs an AMD GPU profile",
		},
		{
			name: "runtime config mode applies", runtimeMode: aimv1alpha1.AcceleratorAllocationDevicePlugin, spec: amd,
			status: profileStatusWith(0, 1), want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name: "runtime config DRA applies to AMD profiles", runtimeMode: aimv1alpha1.AcceleratorAllocationDRA, spec: amd,
			status: profileStatusWith(1, 1), existing: devicePluginISVC, want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "runtime config DRA leaves NVIDIA profiles on the device plugin", runtimeMode: aimv1alpha1.AcceleratorAllocationDRA,
			spec: nvidia, status: profileStatusWith(1, 0), want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name: "runtime config DRA leaves LLMInferenceService serving on the device plugin", runtimeMode: aimv1alpha1.AcceleratorAllocationDRA,
			spec: amd, servesLLM: true, status: profileStatusWith(1, 1), want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name: "service mode overrides the runtime config", serviceMode: aimv1alpha1.AcceleratorAllocationDRA,
			runtimeMode: aimv1alpha1.AcceleratorAllocationDevicePlugin, spec: amd,
			status: profileStatusWith(1, 1), want: aimv1alpha1.AcceleratorAllocationDRA,
		},
		{
			name: "Auto uses the device plugin for LLMInferenceService serving", spec: amd, servesLLM: true,
			status: profileStatusWith(0, 1), want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name: "Auto uses the device plugin for a service that requests amd.com/gpu", spec: amd,
			resources: gpuResources, status: profileStatusWith(0, 1), want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name:        "runtime config DRA leaves a service that requests amd.com/gpu on the device plugin",
			runtimeMode: aimv1alpha1.AcceleratorAllocationDRA, spec: amd, resources: gpuResources,
			status: profileStatusWith(1, 1), want: aimv1alpha1.AcceleratorAllocationDevicePlugin,
		},
		{
			name: "explicit DRA with amd.com/gpu in spec.resources", serviceMode: aimv1alpha1.AcceleratorAllocationDRA,
			spec: amd, resources: gpuResources, status: profileStatusWith(0, 1),
			want: aimv1alpha1.AcceleratorAllocationDRA, wantErrSubstr: "spec.resources requests amd.com/gpu",
		},
		{
			name: "explicit DRA with LLMInferenceService serving", serviceMode: aimv1alpha1.AcceleratorAllocationDRA,
			spec: amd, servesLLM: true, status: profileStatusWith(0, 1),
			want: aimv1alpha1.AcceleratorAllocationDRA, wantErrSubstr: "not supported for services with spec.servingAPI LLMInferenceService",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &aimv1alpha2.AIMService{}
			service.Spec.Resources = tt.resources
			service.Status.AcceleratorAllocation = tt.decided
			if tt.serviceMode != "" {
				service.Spec.AcceleratorAllocation = withAllocationMode(tt.serviceMode)
			}
			var runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon
			if tt.runtimeMode != "" {
				runtimeConfig = &aimv1alpha1.AIMRuntimeConfigCommon{}
				runtimeConfig.AcceleratorAllocation = withAllocationMode(tt.runtimeMode)
			}
			pods := tt.pods
			if pods == nil && !tt.podsUnknown {
				pods = &corev1.PodList{}
			}
			now := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
			var noNodesSince *metav1.Time
			if tt.noNodesFor > 0 {
				noNodesSince = &metav1.Time{Time: now.Add(-tt.noNodesFor)}
			}
			got := decideAllocation(allocationInput{
				service:       service,
				servesLLM:     tt.servesLLM,
				profileName:   "profile",
				spec:          tt.spec,
				nodes:         tt.status.MatchingNodesByAllocation,
				existing:      tt.existing,
				pods:          pods,
				runtimeConfig: runtimeConfig,
				noNodesSince:  noNodesSince,
				now:           now,
			})
			if got.mode != tt.want {
				t.Errorf("mode = %q, want %q", got.mode, tt.want)
			}
			if got.heldByPods != tt.wantHeld {
				t.Errorf("heldByPods = %v, want %v", got.heldByPods, tt.wantHeld)
			}
			switch {
			case tt.wantSwitchIn == 0 && got.switchAt != nil:
				t.Errorf("switchAt = %v, want no pending move", got.switchAt)
			case tt.wantSwitchIn > 0 && (got.switchAt == nil || !got.switchAt.Time.Equal(now.Add(tt.wantSwitchIn))):
				t.Errorf("switchAt = %v, want %v", got.switchAt, now.Add(tt.wantSwitchIn))
			}
			if (got.err != nil) != (tt.wantErrSubstr != "") || (got.err != nil && !strings.Contains(got.err.Error(), tt.wantErrSubstr)) {
				t.Errorf("err = %v, want one containing %q", got.err, tt.wantErrSubstr)
			}
		})
	}
}

func TestNoNodesForAllocationSince(t *testing.T) {
	since := metav1.NewTime(time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC))
	withCondition := func(status metav1.ConditionStatus, reason string) *aimv1alpha2.AIMService {
		service := &aimv1alpha2.AIMService{}
		service.Status.Conditions = []metav1.Condition{{
			Type: profileReadyCondition, Status: status, Reason: reason, LastTransitionTime: since,
		}}
		return service
	}
	if got := noNodesForAllocationSince(withCondition(metav1.ConditionFalse, aimv1alpha1.AIMServiceReasonNoNodesForAllocation)); got == nil || !got.Equal(&since) {
		t.Errorf("NoNodesForAllocation: got %v, want %v", got, since)
	}
	for name, service := range map[string]*aimv1alpha2.AIMService{
		"no condition":       {},
		"profile ready":      withCondition(metav1.ConditionTrue, aimv1alpha1.AIMServiceReasonProfileResolved),
		"another reason":     withCondition(metav1.ConditionFalse, aimv1alpha1.AIMServiceReasonProfileNotReady),
		"unknown, same name": withCondition(metav1.ConditionUnknown, aimv1alpha1.AIMServiceReasonNoNodesForAllocation),
	} {
		if got := noNodesForAllocationSince(service); got != nil {
			t.Errorf("%s: got %v, want nil", name, got)
		}
	}
}

func TestNoNodesForAllocationMessageNamesTheMove(t *testing.T) {
	switchAt := metav1.NewTime(time.Date(2026, 12, 10, 9, 2, 0, 0, time.UTC))
	decision := allocationDecision{mode: aimv1alpha1.AcceleratorAllocationDevicePlugin, draSupported: true, switchAt: &switchAt}
	got := noNodesForAllocationMessage("profile", decision, &aimv1alpha2.AIMProfileMatchingNodes{DRA: 1}, false)
	want := "the service moves to DRA allocation at 2026-12-10T09:02:00Z unless a DevicePlugin node can serve it by then"
	if !strings.Contains(got, want) {
		t.Errorf("message = %q, want it to contain %q", got, want)
	}
	if strings.Contains(got, "set acceleratorAllocation.mode") {
		t.Errorf("message = %q, want no mode hint while the service is about to move", got)
	}
}

func TestBuildResourceClaimTemplate(t *testing.T) {
	service := &aimv1alpha2.AIMService{ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns"}}
	spec := sampleProfileSpec()
	spec.AcceleratorCount = 4
	request, ok := aimprofile.NewDRAClaimRequest(*spec, aimprofile.ResolveProfileResources(*spec))
	if !ok {
		t.Fatal("NewDRAClaimRequest() = false for an MI300X profile")
	}

	template, err := buildResourceClaimTemplate(service, request)
	if err != nil {
		t.Fatal(err)
	}
	if template.Namespace != "ns" || !strings.HasPrefix(template.Name, testServiceName+"-gpus-") {
		t.Errorf("template key = %s/%s", template.Namespace, template.Name)
	}
	devices := template.Spec.Spec.Devices
	if len(devices.Requests) != 1 || devices.Requests[0].Exactly == nil {
		t.Fatalf("requests = %+v, want one exact request", devices.Requests)
	}
	exact := devices.Requests[0].Exactly
	if exact.DeviceClassName != "gpu.amd.com" || exact.Count != 4 || exact.Selectors[0].CEL.Expression != request.Selector {
		t.Errorf("request = %+v, want 4 devices of class gpu.amd.com matching %q", exact, request.Selector)
	}
	if len(devices.Constraints) != 1 || string(*devices.Constraints[0].MatchAttribute) != "gpu.amd.com/deviceID" {
		t.Errorf("constraints = %+v, want all devices of one model", devices.Constraints)
	}

	single := request
	single.Count = 1
	one, err := buildResourceClaimTemplate(service, single)
	if err != nil {
		t.Fatal(err)
	}
	if one.Name == template.Name {
		t.Error("a different device request must use a different template name: pod claims cannot change")
	}
	if len(one.Spec.Spec.Devices.Constraints) != 0 {
		t.Errorf("a single-device request has constraints %+v", one.Spec.Spec.Devices.Constraints)
	}

	rewritten := request
	rewritten.Selector += " && true"
	if same, err := buildResourceClaimTemplate(service, rewritten); err != nil || same.Name != template.Name {
		t.Errorf("name = %v (err %v), want %s: rewriting the selector must not restart DRA services", same, err, template.Name)
	}

	long := strings.Repeat("a", 70)
	first := &aimv1alpha2.AIMService{ObjectMeta: metav1.ObjectMeta{Name: long + "-one", Namespace: "ns"}}
	second := &aimv1alpha2.AIMService{ObjectMeta: metav1.ObjectMeta{Name: long + "-two", Namespace: "ns"}}
	firstTemplate, err := buildResourceClaimTemplate(first, request)
	if err != nil {
		t.Fatal(err)
	}
	secondTemplate, err := buildResourceClaimTemplate(second, request)
	if err != nil {
		t.Fatal(err)
	}
	if firstTemplate.Name == secondTemplate.Name {
		t.Errorf("services %s and %s share template %s", first.Name, second.Name, firstTemplate.Name)
	}
}

func draObservation(t *testing.T, service *aimv1alpha2.AIMService) ServiceObservation {
	t.Helper()
	spec := sampleProfileSpec()
	obs := ServiceObservation{
		resolvedProfileSpec:   spec,
		resolvedProfileStatus: profileStatusWith(0, 1),
		profileName:           testProfileA,
		isvcName:              "service-isvc",
	}
	obs.service = service
	obs.allocation = allocationDecision{mode: aimv1alpha1.AcceleratorAllocationDRA}
	obs.profileRuntimeName = serving.DRARuntimeName(testProfileA, *spec)
	return obs
}

func TestBuildInferenceServiceFromProfile_DRA(t *testing.T) {
	service := &aimv1alpha2.AIMService{ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns"}}
	service.Spec.Resources = &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("16")}}
	obs := draObservation(t, service)
	obs.effectiveResources = &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU: resource.MustParse("16"),
			corev1.ResourceName(constants.AMDGPUResourceName): resource.MustParse("1"),
		},
		Limits: corev1.ResourceList{corev1.ResourceName(constants.AMDGPUResourceName): resource.MustParse("1")},
	}

	if isvc := buildInferenceServiceFromProfile(service, obs); isvc != nil {
		t.Fatal("a DRA InferenceService was built without its ResourceClaimTemplate")
	}

	composeAllocation(&obs)
	if obs.configErr != nil || obs.desiredClaimTemplate == nil {
		t.Fatalf("composeAllocation() configErr = %v, template = %v", obs.configErr, obs.desiredClaimTemplate)
	}
	isvc := buildInferenceServiceFromProfile(service, obs)
	if isvc == nil {
		t.Fatal("buildInferenceServiceFromProfile() = nil")
	}
	if got := *isvc.Spec.Predictor.Model.Runtime; got != serving.DRARuntimeName(testProfileA, *sampleProfileSpec()) {
		t.Errorf("runtime = %s, want the DRA variant", got)
	}
	claims := isvc.Spec.Predictor.ResourceClaims
	if len(claims) != 1 || claims[0].Name != draClaimName || *claims[0].ResourceClaimTemplateName != obs.desiredClaimTemplate.Name {
		t.Errorf("pod claims = %+v, want one from %s", claims, obs.desiredClaimTemplate.Name)
	}
	resources := isvc.Spec.Predictor.Model.Resources
	if len(resources.Claims) != 1 || resources.Claims[0].Name != draClaimName {
		t.Errorf("container claims = %+v", resources.Claims)
	}
	if _, ok := resources.Requests[corev1.ResourceName(constants.AMDGPUResourceName)]; ok {
		t.Errorf("DRA container requests %s: %v", constants.AMDGPUResourceName, resources.Requests)
	}
	if cpu := resources.Requests[corev1.ResourceCPU]; cpu.String() != "16" {
		t.Errorf("CPU request = %s, want the service override", cpu.String())
	}
	wantToleration := corev1.Toleration{Key: constants.AMDGPUResourceName, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}
	if tolerations := isvc.Spec.Predictor.Tolerations; len(tolerations) != 1 || tolerations[0] != wantToleration {
		t.Errorf("tolerations = %+v, want only the amd.com/gpu NoSchedule toleration", tolerations)
	}

	service.Spec.Tolerations = []corev1.Toleration{wantToleration, {Key: "dedicated", Operator: corev1.TolerationOpExists}}
	isvc = buildInferenceServiceFromProfile(service, obs)
	if len(isvc.Spec.Predictor.Tolerations) != 2 {
		t.Errorf("tolerations = %+v, want the service's two without a duplicate", isvc.Spec.Predictor.Tolerations)
	}
}

func TestComposeAllocationRejectsInvalidDRAServices(t *testing.T) {
	unknownModel := draObservation(t, &aimv1alpha2.AIMService{ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns"}})
	unknownModel.resolvedProfileSpec.AcceleratorModel = "MI999"
	composeAllocation(&unknownModel)
	if unknownModel.configErr == nil || !strings.Contains(unknownModel.configErr.Error(), "no AMD GPU device IDs are known") {
		t.Errorf("configErr = %v, want the unknown model rejected", unknownModel.configErr)
	}

	nvidia := draObservation(t, &aimv1alpha2.AIMService{ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns"}})
	nvidia.allocation.err = errTestAllocation
	composeAllocation(&nvidia)
	if nvidia.configErr != errTestAllocation {
		t.Errorf("configErr = %v, want the allocation decision's error", nvidia.configErr)
	}
	if got := nvidia.getConfigHealth().GetReason(); got != aimv1alpha1.AIMServiceReasonAcceleratorAllocationUnsupported {
		t.Errorf("config health reason = %s, want %s", got, aimv1alpha1.AIMServiceReasonAcceleratorAllocationUnsupported)
	}
}

var errTestAllocation = errors.New("allocation")

func TestAllocationAvailable(t *testing.T) {
	dra := allocationDecision{mode: aimv1alpha1.AcceleratorAllocationDRA}
	devicePlugin := allocationDecision{mode: aimv1alpha1.AcceleratorAllocationDevicePlugin}
	legacy := &aimv1alpha2.AIMProfileStatus{Status: constants.AIMStatusReady}

	if !allocationAvailable(devicePlugin, legacy) || allocationAvailable(dra, legacy) {
		t.Error("a status without the breakdown made profiles Ready through device-plugin nodes only")
	}
	if allocationAvailable(devicePlugin, profileStatusWith(0, 2)) || !allocationAvailable(dra, profileStatusWith(0, 2)) {
		t.Error("allocationAvailable does not follow the breakdown")
	}
	draNodes := profileStatusWith(0, 2).MatchingNodesByAllocation
	supported := devicePlugin
	supported.draSupported = true
	if message := noNodesForAllocationMessage("p", supported, draNodes, false); !strings.Contains(message, "set acceleratorAllocation.mode to DRA") {
		t.Errorf("message = %q, want a pointer to DRA", message)
	}
	if message := noNodesForAllocationMessage("p", devicePlugin, draNodes, false); strings.Contains(message, "acceleratorAllocation.mode") {
		t.Errorf("message = %q, want no pointer to DRA for a service that can't use it", message)
	}
}

// A service with spec.resources is matched against the nodes that fit its
// resources, so it explains a missing allocation mode the same way.
func TestProfileHealthWithResourceOverrideExplainsAllocation(t *testing.T) {
	tests := []struct {
		name        string
		match       aimprofile.NodeMatchResult
		wantReason  string
		wantMessage string
	}{
		{
			name:       "held by pods, DRA nodes fit",
			match:      aimprofile.NodeMatchResult{MatchingNodes: 0, DRAMatchingNodes: 1},
			wantReason: aimv1alpha1.AIMServiceReasonNoNodesForAllocation,
			wantMessage: "with the service resource override and DevicePlugin allocation (device-plugin nodes: 0, DRA nodes: 1); " +
				"the service moves to DRA allocation once its DevicePlugin pods have stopped",
		},
		{
			name:        "no node fits either mode",
			match:       aimprofile.NodeMatchResult{},
			wantReason:  aimv1alpha1.AIMServiceReasonProfileNotReady,
			wantMessage: "with the service resource override and DevicePlugin allocation",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &aimv1alpha2.AIMService{ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns"}}
			service.Spec.Resources = &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("16")}}
			obs := draObservation(t, service)
			obs.resolvedProfileStatus.Deployable = true
			obs.allocation = allocationDecision{mode: aimv1alpha1.AcceleratorAllocationDevicePlugin, heldByPods: true}
			obs.serviceResourceMatchEvaluated = true
			obs.serviceResourceMatch = tt.match

			health := obs.getProfileHealth()
			if health.State != constants.AIMStatusNotAvailable || health.Reason != tt.wantReason ||
				!strings.Contains(health.Message, tt.wantMessage) {
				t.Errorf("profile health = %s %s: %q, want %s %s containing %q",
					health.State, health.Reason, health.Message, constants.AIMStatusNotAvailable, tt.wantReason, tt.wantMessage)
			}
			if !health.UserFixable {
				t.Error("waiting for nodes logs at error level")
			}
		})
	}
}

// A service made before the allocation modes requests amd.com/gpu. When a
// DeviceClass maps amd.com/gpu, its pod still runs on a DRA node, so the
// device-plugin mode that Auto keeps for it must find that node.
func TestAutoKeepsRunningDevicePluginServiceOnMappedDRANode(t *testing.T) {
	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "dra", Labels: map[string]string{
			aimprofile.AcceleratorLabelPrefix + "MI300X":                                    "8",
			aimprofile.PartitioningSchemeLabelPrefix + aimprofile.PartitioningSchemeDefault: "8",
		}},
		Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("192"),
			corev1.ResourceMemory: resource.MustParse("1Ti"),
		}},
	}
	slice := &resourcev1.ResourceSlice{
		ObjectMeta: metav1.ObjectMeta{Name: "dra"},
		Spec: resourcev1.ResourceSliceSpec{
			Driver:   constants.AMDGPUDRADriverName,
			NodeName: ptr.To("dra"),
			Pool:     resourcev1.ResourcePool{Name: "dra", Generation: 1, ResourceSliceCount: 1},
			Devices: []resourcev1.Device{{
				Name: "gpu-0",
				Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
					"deviceID":         {StringValue: ptr.To("0x74a1")},
					"type":             {StringValue: ptr.To(aimprofile.DRADeviceTypeGPU)},
					"partitionProfile": {StringValue: ptr.To(aimprofile.DRAUnpartitionedProfile)},
				},
			}},
		},
	}
	class := &resourcev1.DeviceClass{
		ObjectMeta: metav1.ObjectMeta{Name: constants.AMDGPUDRADriverName},
		Spec:       resourcev1.DeviceClassSpec{ExtendedResourceName: ptr.To(constants.AMDGPUResourceName)},
	}
	spec := sampleProfileSpec()
	service := &aimv1alpha2.AIMService{ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns"}}
	profile := &aimv1alpha2.AIMClusterProfile{ObjectMeta: metav1.ObjectMeta{Name: testClusterProfileName}}
	c, _ := newProfileRuntimePipelineFixture(t, service, profile, node, slice, class)

	inventory, err := aimprofile.ListNodeInventory(context.Background(), c, true)
	if err != nil {
		t.Fatal(err)
	}
	match := aimprofile.MatchProfileNodes(inventory, *spec, aimprofile.ResolveProfileResources(*spec))
	status := profileStatusWith(match.MatchingNodes, match.DRAMatchingNodes)
	running := &servingv1beta1.InferenceService{}
	running.Spec.Predictor.Model = &servingv1beta1.ModelSpec{Runtime: ptr.To(serving.RuntimeName(testClusterProfileName))}

	decision := decideAllocation(allocationInput{
		service:     service,
		profileName: testClusterProfileName,
		spec:        spec,
		nodes:       status.MatchingNodesByAllocation,
		existing:    running,
	})

	if decision.mode != aimv1alpha1.AcceleratorAllocationDevicePlugin || !allocationAvailable(decision, status) {
		t.Errorf("mode %q, nodes available %t (device plugin %d, DRA %d); want DevicePlugin with a node",
			decision.mode, allocationAvailable(decision, status), match.MatchingNodes, match.DRAMatchingNodes)
	}
}

func TestStaleClaimTemplateCleanup(t *testing.T) {
	named := func(name string) resourcev1.ResourceClaimTemplate {
		return resourcev1.ResourceClaimTemplate{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns"}}
	}
	current, old := named("svc-gpus-current"), named("svc-gpus-old")
	claiming := func(template string) []corev1.PodResourceClaim {
		if template == "" {
			return nil
		}
		return []corev1.PodResourceClaim{{Name: draClaimName, ResourceClaimTemplateName: ptr.To(template)}}
	}
	isvcClaiming := func(template string) controllerutils.FetchResult[*servingv1beta1.InferenceService] {
		isvc := currentReadyInferenceService("ns")
		isvc.Spec.Predictor.ResourceClaims = claiming(template)
		return controllerutils.FetchResult[*servingv1beta1.InferenceService]{Value: isvc}
	}
	podsClaiming := func(templates ...string) *controllerutils.FetchResult[*corev1.PodList] {
		list := &corev1.PodList{}
		for _, template := range templates {
			list.Items = append(list.Items, corev1.Pod{Spec: corev1.PodSpec{ResourceClaims: claiming(template)}})
		}
		return &controllerutils.FetchResult[*corev1.PodList]{Value: list}
	}
	rolledOut := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Generation: 2},
		Spec:       appsv1.DeploymentSpec{Replicas: ptr.To[int32](1)},
		Status:     appsv1.DeploymentStatus{ObservedGeneration: 2, Replicas: 1, UpdatedReplicas: 1, AvailableReplicas: 1},
	}
	rollingOut := rolledOut.DeepCopy()
	rollingOut.Status.UpdatedReplicas = 0
	notFound := controllerutils.FetchResult[*servingv1beta1.InferenceService]{
		Error: apierrors.NewNotFound(schema.GroupResource{Resource: "inferenceservices"}, "svc"),
	}

	tests := []struct {
		name       string
		desired    *resourcev1.ResourceClaimTemplate
		isvc       controllerutils.FetchResult[*servingv1beta1.InferenceService]
		pods       *controllerutils.FetchResult[*corev1.PodList]
		deployment *appsv1.Deployment
		want       []string
	}{
		{
			name: "rollout onto the new template finished", desired: &current,
			isvc: isvcClaiming(current.Name), pods: podsClaiming(current.Name), deployment: rolledOut, want: []string{old.Name},
		},
		{
			name: "rollout onto the device plugin finished",
			isvc: isvcClaiming(""), pods: podsClaiming(""), deployment: rolledOut, want: []string{current.Name, old.Name},
		},
		{name: "no InferenceService", desired: &current, isvc: notFound, want: []string{old.Name}},
		{
			name: "InferenceService still claims from the old template", desired: &current,
			isvc: isvcClaiming(old.Name), pods: podsClaiming(old.Name), deployment: rolledOut,
		},
		{
			name: "rollout in progress", desired: &current,
			isvc: isvcClaiming(current.Name), pods: podsClaiming(current.Name, old.Name), deployment: rollingOut,
		},
		{
			name: "a terminating pod claims from the old template", desired: &current,
			isvc: isvcClaiming(current.Name), pods: podsClaiming(current.Name, old.Name), deployment: rolledOut,
		},
		{name: "pods not observed", desired: &current, isvc: isvcClaiming(current.Name), deployment: rolledOut},
		{
			name: "InferenceService not observed", desired: &current,
			isvc: controllerutils.FetchResult[*servingv1beta1.InferenceService]{Error: errors.New("boom")},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			obs := ServiceObservation{ServiceFetchResult: ServiceFetchResult{
				inferenceService:     tt.isvc,
				inferenceServicePods: tt.pods,
				predictorDeployment:  controllerutils.FetchResult[*appsv1.Deployment]{Value: tt.deployment},
				claimTemplates: controllerutils.FetchResult[[]resourcev1.ResourceClaimTemplate]{
					Value: []resourcev1.ResourceClaimTemplate{current, old},
				},
			}}
			obs.desiredClaimTemplate = tt.desired
			plan := controllerutils.PlanResult{}
			planStaleClaimTemplateCleanup(&plan, obs)
			var got []string
			for _, obj := range plan.GetToDelete() {
				got = append(got, obj.GetName())
			}
			if strings.Join(got, ",") != strings.Join(tt.want, ",") {
				t.Errorf("deleted = %v, want %v", got, tt.want)
			}
		})
	}
}

// A service whose profileOverrides change the GPU model runs its overlay
// profile, so the node counts that decide Auto come from the overlay's status.
func TestAutoAllocationUsesOverlayProfileNodes(t *testing.T) {
	ctx := context.Background()
	service := &aimv1alpha2.AIMService{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns", UID: "service-uid"},
		Spec: aimv1alpha1.AIMServiceSpec{
			Profile:          &aimv1alpha1.AIMServiceProfileConfig{Name: testClusterProfileName},
			ProfileOverrides: &aimv1alpha1.AIMServiceProfileOverrides{AcceleratorModel: "MI325X"},
		},
	}
	seed := &aimv1alpha2.AIMClusterProfile{
		ObjectMeta: metav1.ObjectMeta{Name: testClusterProfileName, UID: "profile-uid"},
		Spec:       aimv1alpha2.AIMClusterProfileSpec{AIMProfileSpecCommon: *sampleProfileSpec()},
		Status:     *profileStatusWith(1, 0),
	}
	seed.Status.Deployable = true

	c, pipeline := newProfileRuntimePipelineFixture(t, service, seed)
	reconcileCtx := controllerutils.ReconcileContext[*aimv1alpha2.AIMService]{Object: service}
	obs := pipeline.Reconciler.ComposeState(ctx, reconcileCtx, pipeline.Reconciler.FetchRemoteState(ctx, c, reconcileCtx))
	if obs.desiredOverlayProfile == nil {
		t.Fatalf("no overlay profile (configErr %v)", obs.configErr)
	}
	overlay := obs.desiredOverlayProfile.DeepCopy()
	overlay.Generation = 1
	overlay.Status = *profileStatusWith(0, 1)
	overlay.Status.ObservedGeneration = 1
	if err := c.Create(ctx, overlay); err != nil {
		t.Fatal(err)
	}

	obs = pipeline.Reconciler.ComposeState(ctx, reconcileCtx, pipeline.Reconciler.FetchRemoteState(ctx, c, reconcileCtx))
	if obs.profileName != overlay.Name || obs.allocation.mode != aimv1alpha1.AcceleratorAllocationDRA {
		t.Errorf("profile %s, allocation %q; want %s with DRA, from the overlay's DRA-only nodes",
			obs.profileName, obs.allocation.mode, overlay.Name)
	}
	if obs.profileRuntimeName != serving.DRARuntimeName(overlay.Name, overlay.Spec.AIMProfileSpecCommon) {
		t.Errorf("runtime = %s, want the overlay's DRA variant", obs.profileRuntimeName)
	}
}

func TestFetchListsClaimTemplatesOnlyWhenDRAAPIServed(t *testing.T) {
	service := &aimv1alpha2.AIMService{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns", UID: "service-uid"},
		Spec: aimv1alpha1.AIMServiceSpec{
			Profile: &aimv1alpha1.AIMServiceProfileConfig{Name: testClusterProfileName},
		},
	}
	profile := &aimv1alpha2.AIMClusterProfile{
		ObjectMeta: metav1.ObjectMeta{Name: testClusterProfileName, UID: "profile-uid"},
		Spec:       aimv1alpha2.AIMClusterProfileSpec{AIMProfileSpecCommon: *sampleProfileSpec()},
		Status:     *profileStatusWith(1, 1),
	}
	profile.Status.Deployable = true
	template := &resourcev1.ResourceClaimTemplate{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "old-template",
			Namespace: "ns",
			Labels:    map[string]string{constants.LabelService: testServiceName},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: aimv1alpha2.GroupVersion.String(),
				Kind:       "AIMService",
				Name:       testServiceName,
				UID:        service.UID,
				Controller: ptr.To(true),
			}},
		},
	}
	c, pipeline := newProfileRuntimePipelineFixture(t, service, profile, template)
	reconciler := pipeline.Reconciler.(*ProfileServiceReconciler)
	reconcileCtx := controllerutils.ReconcileContext[*aimv1alpha2.AIMService]{Object: service}

	for _, tc := range []struct {
		draAPIServed bool
		want         int
	}{{draAPIServed: true, want: 1}, {draAPIServed: false, want: 0}} {
		reconciler.DRAAPIServed = tc.draAPIServed
		fetched := reconciler.FetchRemoteState(context.Background(), c, reconcileCtx)
		if got := len(fetched.claimTemplates.Value); got != tc.want || fetched.claimTemplates.Error != nil {
			t.Errorf("DRAAPIServed %v: %d templates (error %v), want %d",
				tc.draAPIServed, got, fetched.claimTemplates.Error, tc.want)
		}
	}
}

func TestComposeDecidesAutoAllocationFromServiceResources(t *testing.T) {
	gpuLabels := map[string]string{
		aimprofile.AcceleratorLabelPrefix + "MI300X":                                    "8",
		aimprofile.PartitioningSchemeLabelPrefix + aimprofile.PartitioningSchemeDefault: "8",
	}
	node := func(name, cpu string, devicePluginGPUs bool) *corev1.Node {
		allocatable := corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(cpu),
			corev1.ResourceMemory: resource.MustParse("1Ti"),
		}
		if devicePluginGPUs {
			allocatable[corev1.ResourceName(constants.AMDGPUResourceName)] = resource.MustParse("8")
		}
		return &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: name, Labels: gpuLabels},
			Status:     corev1.NodeStatus{Allocatable: allocatable},
		}
	}
	slice := &resourcev1.ResourceSlice{
		ObjectMeta: metav1.ObjectMeta{Name: "dra"},
		Spec: resourcev1.ResourceSliceSpec{
			Driver:   constants.AMDGPUDRADriverName,
			NodeName: ptr.To("dra"),
			Pool:     resourcev1.ResourcePool{Name: "dra", Generation: 1, ResourceSliceCount: 1},
			Devices: []resourcev1.Device{{
				Name: "gpu-0",
				Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
					"deviceID":         {StringValue: ptr.To("0x74a1")},
					"type":             {StringValue: ptr.To(aimprofile.DRADeviceTypeGPU)},
					"partitionProfile": {StringValue: ptr.To(aimprofile.DRAUnpartitionedProfile)},
				},
			}},
		},
	}

	tests := []struct {
		name      string
		resources *corev1.ResourceRequirements
		want      aimv1alpha1.AcceleratorAllocationMode
	}{
		{name: "profile defaults fit both kinds of node", want: aimv1alpha1.AcceleratorAllocationDevicePlugin},
		{
			name:      "the CPU override fits only the DRA node",
			resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100")}},
			want:      aimv1alpha1.AcceleratorAllocationDRA,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := &aimv1alpha2.AIMService{
				ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns", UID: "service-uid"},
				Spec: aimv1alpha1.AIMServiceSpec{
					Profile:   &aimv1alpha1.AIMServiceProfileConfig{Name: testClusterProfileName},
					Resources: tt.resources,
				},
			}
			profile := &aimv1alpha2.AIMClusterProfile{
				ObjectMeta: metav1.ObjectMeta{Name: testClusterProfileName, UID: "profile-uid"},
				Spec:       aimv1alpha2.AIMClusterProfileSpec{AIMProfileSpecCommon: *sampleProfileSpec()},
				Status:     *profileStatusWith(1, 1),
			}
			profile.Status.Deployable = true
			c, pipeline := newProfileRuntimePipelineFixture(t, service, profile, node("dp", "8", true), node("dra", "192", false), slice)

			reconcileCtx := controllerutils.ReconcileContext[*aimv1alpha2.AIMService]{Object: service}
			fetched := pipeline.Reconciler.FetchRemoteState(context.Background(), c, reconcileCtx)
			obs := pipeline.Reconciler.ComposeState(context.Background(), reconcileCtx, fetched)
			if obs.allocation.mode != tt.want {
				t.Errorf("allocation mode = %q, want %q", obs.allocation.mode, tt.want)
			}
		})
	}
}

func TestAutoKeepsTheModeWhileItsPodsHoldGPUs(t *testing.T) {
	ctx := context.Background()
	service := &aimv1alpha2.AIMService{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns", UID: "service-uid"},
		Spec: aimv1alpha1.AIMServiceSpec{
			Profile: &aimv1alpha1.AIMServiceProfileConfig{Name: testClusterProfileName},
		},
	}
	profile := &aimv1alpha2.AIMClusterProfile{
		ObjectMeta: metav1.ObjectMeta{Name: testClusterProfileName, UID: "profile-uid"},
		Spec:       aimv1alpha2.AIMClusterProfileSpec{AIMProfileSpecCommon: *sampleProfileSpec()},
		Status:     *profileStatusWith(1, 0),
	}
	profile.Status.Deployable = true
	c, pipeline := newProfileRuntimePipelineFixture(t, service, profile)
	serviceKey := client.ObjectKey{Name: testServiceName, Namespace: "ns"}
	for range 2 {
		runProfileServicePipelineCycle(t, ctx, pipeline, getProfileServiceForTest(t, ctx, c, serviceKey))
	}
	isvcName, err := v1alpha1service.GenerateInferenceServiceName(testServiceName, "ns")
	if err != nil {
		t.Fatal(err)
	}
	isvcKey := client.ObjectKey{Name: isvcName, Namespace: "ns"}
	devicePluginRuntime := serving.RuntimeName(testClusterProfileName)
	assertInferenceServiceRuntime(t, getObjectForTest(t, ctx, c, isvcKey, &servingv1beta1.InferenceService{}), devicePluginRuntime)

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "predictor",
			Namespace: "ns",
			Labels:    map[string]string{constants.LabelKServeInferenceService: isvcName},
		},
		Spec:   corev1.PodSpec{NodeName: "node-a"},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
	}
	if err := c.Create(ctx, pod); err != nil {
		t.Fatal(err)
	}
	profile = getObjectForTest(t, ctx, c, client.ObjectKey{Name: testClusterProfileName}, &aimv1alpha2.AIMClusterProfile{})
	profile.Status = *profileStatusWith(0, 1)
	profile.Status.Deployable = true
	if err := c.Update(ctx, profile); err != nil {
		t.Fatal(err)
	}

	compose := func() ServiceObservation {
		reconcileCtx := controllerutils.ReconcileContext[*aimv1alpha2.AIMService]{Object: getProfileServiceForTest(t, ctx, c, serviceKey)}
		return pipeline.Reconciler.ComposeState(ctx, reconcileCtx, pipeline.Reconciler.FetchRemoteState(ctx, c, reconcileCtx))
	}
	obs := compose()
	if obs.allocation.mode != aimv1alpha1.AcceleratorAllocationDevicePlugin || !obs.allocation.heldByPods {
		t.Fatalf("allocation = %+v, want DevicePlugin held by the running device-plugin pod", obs.allocation)
	}
	health := obs.getProfileHealth()
	if health.Reason != aimv1alpha1.AIMServiceReasonNoNodesForAllocation ||
		!strings.Contains(health.Message, "moves to DRA allocation once its DevicePlugin pods have stopped") {
		t.Errorf("profile health = %s: %q, want NoNodesForAllocation explaining the wait", health.Reason, health.Message)
	}
	if !health.UserFixable {
		t.Error("the held state logs at error level")
	}
	runProfileServicePipelineCycle(t, ctx, pipeline, getProfileServiceForTest(t, ctx, c, serviceKey))
	assertInferenceServiceRuntime(t, getObjectForTest(t, ctx, c, isvcKey, &servingv1beta1.InferenceService{}), devicePluginRuntime)

	if err := c.Delete(ctx, pod); err != nil {
		t.Fatal(err)
	}
	obs = compose()
	if obs.allocation.mode != aimv1alpha1.AcceleratorAllocationDevicePlugin || obs.allocation.switchAt == nil {
		t.Fatalf("allocation after the pod stopped = %+v, want DevicePlugin until the switch delay has passed", obs.allocation)
	}
	if plan := pipeline.Reconciler.PlanResources(ctx, controllerutils.ReconcileContext[*aimv1alpha2.AIMService]{}, obs); plan.RequeueAfter <= 0 ||
		plan.RequeueAfter > allocationSwitchDelay {
		t.Errorf("RequeueAfter = %v, want the rest of the %v switch delay", plan.RequeueAfter, allocationSwitchDelay)
	}

	// The wait counts from when ProfileReady first reported
	// NoNodesForAllocation, here while the pod held its GPUs. This fixture
	// doesn't write component conditions, so the test writes it.
	reportNoNodesSince := func(since time.Time) {
		t.Helper()
		service := getProfileServiceForTest(t, ctx, c, serviceKey)
		meta.RemoveStatusCondition(&service.Status.Conditions, profileReadyCondition)
		meta.SetStatusCondition(&service.Status.Conditions, metav1.Condition{
			Type:               profileReadyCondition,
			Status:             metav1.ConditionFalse,
			Reason:             aimv1alpha1.AIMServiceReasonNoNodesForAllocation,
			LastTransitionTime: metav1.NewTime(since),
		})
		if err := c.Status().Update(ctx, service); err != nil {
			t.Fatal(err)
		}
	}
	reportNoNodesSince(time.Now().Add(-allocationSwitchDelay / 2))
	if obs := compose(); obs.allocation.mode != aimv1alpha1.AcceleratorAllocationDevicePlugin {
		t.Errorf("allocation within the switch delay = %q, want DevicePlugin", obs.allocation.mode)
	}
	reportNoNodesSince(time.Now().Add(-allocationSwitchDelay))
	if obs := compose(); obs.allocation.mode != aimv1alpha1.AcceleratorAllocationDRA {
		t.Errorf("allocation after the switch delay = %q, want DRA", obs.allocation.mode)
	}

	// The move takes more than one reconcile, and ProfileReady stops
	// reporting NoNodesForAllocation once the service has decided on DRA,
	// which has a node. The service must not wait again.
	runProfileServicePipelineCycle(t, ctx, pipeline, getProfileServiceForTest(t, ctx, c, serviceKey))
	service = getProfileServiceForTest(t, ctx, c, serviceKey)
	if service.Status.AcceleratorAllocation != aimv1alpha1.AcceleratorAllocationDRA {
		t.Fatalf("status.acceleratorAllocation = %q, want DRA", service.Status.AcceleratorAllocation)
	}
	meta.RemoveStatusCondition(&service.Status.Conditions, profileReadyCondition)
	if err := c.Status().Update(ctx, service); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		runProfileServicePipelineCycle(t, ctx, pipeline, getProfileServiceForTest(t, ctx, c, serviceKey))
	}
	draRuntime := serving.DRARuntimeName(testClusterProfileName, profile.Spec.AIMProfileSpecCommon)
	assertInferenceServiceRuntime(t, getObjectForTest(t, ctx, c, isvcKey, &servingv1beta1.InferenceService{}), draRuntime)
}
