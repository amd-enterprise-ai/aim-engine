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
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"testing"

	kservev1alpha1 "github.com/kserve/kserve/pkg/apis/serving/v1alpha1"
	servingv1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	gatewayapiv1 "sigs.k8s.io/gateway-api/apis/v1"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	v1alpha1service "github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimservice"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimprofile"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/serving"
)

// The golden file holds the InferenceService, ServingRuntime and ConfigMap
// that the services below got before AIM Engine allocated GPUs through DRA.
// They use the device plugin, so they must still get exactly these, also in
// a cluster that has DRA nodes.
const devicePluginParityGoldenFile = "testdata/device_plugin_service.golden.json"

var updateDevicePluginParity = flag.Bool("update-device-plugin-parity", false, "rewrite "+devicePluginParityGoldenFile)

type devicePluginParityCase struct {
	name    string
	service func(*aimv1alpha2.AIMService)
	profile func(*aimv1alpha2.AIMProfileSpecCommon)
}

func devicePluginParityCases() []devicePluginParityCase {
	return []devicePluginParityCase{
		{name: "profile defaults"},
		{
			name: "service resources",
			service: func(s *aimv1alpha2.AIMService) {
				s.Spec.Resources = &corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4")},
				}
			},
		},
		{
			name: "service tolerations",
			service: func(s *aimv1alpha2.AIMService) {
				s.Spec.Tolerations = []corev1.Toleration{{Key: "dedicated", Operator: corev1.TolerationOpExists}}
			},
		},
		{
			name: "four GPUs",
			profile: func(p *aimv1alpha2.AIMProfileSpecCommon) {
				p.AcceleratorCount = 4
			},
		},
		{
			name: "NVIDIA profile",
			profile: func(p *aimv1alpha2.AIMProfileSpecCommon) {
				p.AcceleratorVendor = aimv1alpha1.AcceleratorVendorNVIDIA
				p.AcceleratorModel = "H100"
			},
		},
	}
}

func parityGPUNode(name string, devicePluginGPUs bool) *corev1.Node {
	allocatable := corev1.ResourceList{
		corev1.ResourceCPU:    resource.MustParse("192"),
		corev1.ResourceMemory: resource.MustParse("1Ti"),
	}
	if devicePluginGPUs {
		allocatable[corev1.ResourceName(constants.AMDGPUResourceName)] = resource.MustParse("8")
	}
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{
			aimprofile.AcceleratorLabelPrefix + "MI300X":                                    "8",
			aimprofile.PartitioningSchemeLabelPrefix + aimprofile.PartitioningSchemeDefault: "8",
		}},
		Status: corev1.NodeStatus{Allocatable: allocatable},
	}
}

func parityDRASlice(node string) *resourcev1.ResourceSlice {
	devices := make([]resourcev1.Device, 8)
	for i := range devices {
		devices[i] = resourcev1.Device{
			Name: "gpu-" + string(rune('0'+i)),
			Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
				"deviceID":         {StringValue: ptr.To("0x74a1")},
				"type":             {StringValue: ptr.To(aimprofile.DRADeviceTypeGPU)},
				"partitionProfile": {StringValue: ptr.To(aimprofile.DRAUnpartitionedProfile)},
			},
		}
	}
	return &resourcev1.ResourceSlice{
		ObjectMeta: metav1.ObjectMeta{Name: node},
		Spec: resourcev1.ResourceSliceSpec{
			Driver:   constants.AMDGPUDRADriverName,
			NodeName: ptr.To(node),
			Pool:     resourcev1.ResourcePool{Name: node, Generation: 1, ResourceSliceCount: 1},
			Devices:  devices,
		},
	}
}

// runDevicePluginParityCase runs the service pipeline until the
// InferenceService exists, and returns the serving objects without the
// fields the API server sets.
func runDevicePluginParityCase(t *testing.T, tc devicePluginParityCase, withDRANode bool) map[string]any {
	t.Helper()
	ctx := context.Background()
	service := &aimv1alpha2.AIMService{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns", UID: "service-uid"},
		Spec: aimv1alpha1.AIMServiceSpec{
			Profile: &aimv1alpha1.AIMServiceProfileConfig{Name: testClusterProfileName},
		},
	}
	if tc.service != nil {
		tc.service(service)
	}
	profile := &aimv1alpha2.AIMClusterProfile{
		ObjectMeta: metav1.ObjectMeta{Name: testClusterProfileName, UID: "profile-uid"},
		Spec:       aimv1alpha2.AIMClusterProfileSpec{AIMProfileSpecCommon: *sampleProfileSpec()},
		Status: aimv1alpha2.AIMProfileStatus{
			Status:                    constants.AIMStatusReady,
			Deployable:                true,
			MatchingNodes:             1,
			MatchingNodesByAllocation: &aimv1alpha2.AIMProfileMatchingNodes{DevicePlugin: 1},
		},
	}
	if tc.profile != nil {
		tc.profile(&profile.Spec.AIMProfileSpecCommon)
	}
	// As the profile controller resolves them; they feed the predictor's
	// resources and node affinity.
	profile.Status.Resources = aimprofile.ResolveProfileResources(profile.Spec.AIMProfileSpecCommon)
	profile.Status.ResolvedNodeAffinity = aimprofile.BuildProfileNodeAffinity(profile.Spec.AIMProfileSpecCommon)
	objects := []client.Object{service, profile, parityGPUNode("dp", true)}
	if withDRANode {
		profile.Status.MatchingNodes = 2
		profile.Status.MatchingNodesByAllocation.DRA = 1
		objects = append(objects, parityGPUNode("dra", false), parityDRASlice("dra"))
	}

	scheme := runtime.NewScheme()
	for _, addToScheme := range []func(*runtime.Scheme) error{
		corev1.AddToScheme,
		autoscalingv2.AddToScheme,
		aimv1alpha1.AddToScheme,
		aimv1alpha2.AddToScheme,
		kservev1alpha1.AddToScheme,
		servingv1beta1.AddToScheme,
		resourcev1.AddToScheme,
		gatewayapiv1.Install,
	} {
		if err := addToScheme(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&aimv1alpha2.AIMService{}).
		WithObjects(objects...).
		Build()
	recorder := record.NewFakeRecorder(100)
	pipeline := &profileRuntimeTestPipeline{
		Client:         c,
		StatusClient:   c.Status(),
		Recorder:       recorder,
		ControllerName: "service",
		Reconciler:     &ProfileServiceReconciler{Scheme: scheme, Recorder: recorder},
		Scheme:         scheme,
	}

	serviceKey := client.ObjectKeyFromObject(service)
	isvcName, err := v1alpha1service.GenerateInferenceServiceName(testServiceName, "ns")
	if err != nil {
		t.Fatal(err)
	}
	isvc := &servingv1beta1.InferenceService{}
	for cycle := 0; cycle < 4; cycle++ {
		if _, err := pipeline.Run(ctx, getProfileServiceForTest(t, ctx, c, serviceKey)); err != nil {
			t.Fatalf("pipeline cycle %d: %v", cycle, err)
		}
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "ns", Name: isvcName}, isvc); err != nil {
		t.Fatalf("InferenceService: %v", err)
	}
	runtimeKey := client.ObjectKey{Namespace: "ns", Name: serving.RuntimeName(testClusterProfileName)}
	servingRuntime := getObjectForTest(t, ctx, c, runtimeKey, &kservev1alpha1.ServingRuntime{})
	configMap := getObjectForTest(t, ctx, c, runtimeKey, &corev1.ConfigMap{})

	out := map[string]any{}
	for kind, obj := range map[string]client.Object{
		"InferenceService": isvc,
		"ServingRuntime":   servingRuntime,
		"ConfigMap":        configMap,
	} {
		obj.SetResourceVersion("")
		obj.SetManagedFields(nil)
		obj.SetCreationTimestamp(metav1.Time{})
		raw, err := json.Marshal(obj)
		if err != nil {
			t.Fatal(err)
		}
		var generic map[string]any
		if err := json.Unmarshal(raw, &generic); err != nil {
			t.Fatal(err)
		}
		delete(generic, "apiVersion")
		delete(generic, "kind")
		out[kind] = generic
	}
	return out
}

func TestDevicePluginServicesAreUnchanged(t *testing.T) {
	if *updateDevicePluginParity {
		golden := map[string]any{}
		for _, tc := range devicePluginParityCases() {
			golden[tc.name] = runDevicePluginParityCase(t, tc, false)
		}
		raw, err := json.MarshalIndent(golden, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(devicePluginParityGoldenFile, append(raw, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	raw, err := os.ReadFile(devicePluginParityGoldenFile)
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]map[string]any
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	for _, withDRANode := range []bool{false, true} {
		for _, tc := range devicePluginParityCases() {
			name := tc.name
			if withDRANode {
				name += " with a DRA node"
			}
			t.Run(name, func(t *testing.T) {
				want, ok := golden[tc.name]
				if !ok {
					t.Fatalf("no golden result for %q", tc.name)
				}
				got := runDevicePluginParityCase(t, tc, withDRANode)
				for kind, wantObj := range want {
					if !reflect.DeepEqual(got[kind], wantObj) {
						gotJSON, _ := json.MarshalIndent(got[kind], "", "  ")
						wantJSON, _ := json.MarshalIndent(wantObj, "", "  ")
						t.Errorf("%s:\ngot  %s\nwant %s", kind, gotJSON, wantJSON)
					}
				}
			})
		}
	}
}
