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

package aimprofile

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
)

// The golden file holds what profiles reported for noDRAParityNodes before
// AIM Engine read DRA devices, except that the mixed-model reason of AMD nodes
// now points to DRA allocation. A cluster where no node uses the AMD GPU DRA
// driver must still report exactly that.
const noDRAGoldenFile = "testdata/no_dra_matching.golden.json"

func parityScheme(t *testing.T, withResourceAPI bool) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if withResourceAPI {
		if err := resourcev1.AddToScheme(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return scheme
}

func parityNodeObjects() []client.Object {
	nodes := noDRAParityNodes()
	objects := make([]client.Object, len(nodes))
	for i := range nodes {
		objects[i] = &nodes[i]
	}
	return objects
}

func profileParityResult(t *testing.T, inventory NodeInventory, spec aimv1alpha2.AIMProfileSpecCommon) (noDRAParityResult, *aimv1alpha2.AIMProfileStatus) {
	t.Helper()
	resources := ResolveProfileResources(spec)
	match := MatchProfileNodes(inventory, spec, resources)
	status := &aimv1alpha2.AIMProfileStatus{}
	cm := controllerutils.NewConditionManager(nil)
	decorateProfileStatus(status, cm, spec, resources, nil, inventory.DRAErr, match, true, nil, "", "")
	health := appendDRADevicesHealth(buildComponentHealth(spec, nil, match), inventory.DRAErr)
	return newNoDRAParityResult(match, status, cm.Conditions(), health), status
}

func TestMatchingWithoutAMDGPUDRADevicesIsUnchanged(t *testing.T) {
	raw, err := os.ReadFile(noDRAGoldenFile)
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]noDRAParityResult
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}

	nvidiaSlice := amdSlice("nvidia", "mi300x", "mi300x", 1, amdDevice("gpu-0", "0x2330", "gpu", ""))
	nvidiaSlice.Spec.Driver = "gpu.nvidia.com"
	nvidiaClass := &resourcev1.DeviceClass{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu.nvidia.com"},
		Spec:       resourcev1.DeviceClassSpec{ExtendedResourceName: ptr.To("nvidia.com/gpu")},
	}

	clusters := []struct {
		name    string
		scheme  *runtime.Scheme
		objects []client.Object
	}{
		{name: "no ResourceSlices", scheme: parityScheme(t, true), objects: parityNodeObjects()},
		{
			name:    "only another driver's ResourceSlices",
			scheme:  parityScheme(t, true),
			objects: append(parityNodeObjects(), &nvidiaSlice, nvidiaClass),
		},
		{name: "no resource.k8s.io API", scheme: parityScheme(t, false), objects: parityNodeObjects()},
	}
	for _, cluster := range clusters {
		t.Run(cluster.name, func(t *testing.T) {
			c := fake.NewClientBuilder().WithScheme(cluster.scheme).WithObjects(cluster.objects...).Build()
			inventory, err := ListNodeInventory(context.Background(), c, true)
			if err != nil || inventory.DRAErr != nil {
				t.Fatalf("ListNodeInventory() error = %v, DRAErr = %v", err, inventory.DRAErr)
			}
			for _, tc := range noDRAParityCases() {
				want, ok := golden[tc.Name]
				if !ok {
					t.Fatalf("%s: no golden result", tc.Name)
				}
				got, status := profileParityResult(t, inventory, tc.Spec)
				gotJSON, _ := json.MarshalIndent(got, "", "  ")
				wantJSON, _ := json.MarshalIndent(want, "", "  ")
				if string(gotJSON) != string(wantJSON) {
					t.Errorf("%s:\ngot  %s\nwant %s", tc.Name, gotJSON, wantJSON)
				}
				if tc.Spec.AcceleratorType != aimv1alpha1.AcceleratorTypeGPU {
					continue
				}
				wantSplit := aimv1alpha2.AIMProfileMatchingNodes{DevicePlugin: want.MatchingNodes}
				if status.MatchingNodesByAllocation == nil || *status.MatchingNodesByAllocation != wantSplit {
					t.Errorf("%s: MatchingNodesByAllocation = %v, want %+v", tc.Name, status.MatchingNodesByAllocation, wantSplit)
				}
			}
		})
	}
}

// When the DRA devices can't be read, nodes are matched as on a cluster
// without DRA, and the error is reported in its own condition, which doesn't
// gate readiness.
func TestListNodeInventoryKeepsNodesWhenDRADevicesCannotBeRead(t *testing.T) {
	denied := errors.New(`deviceclasses.resource.k8s.io is forbidden`)
	for _, failing := range []client.ObjectList{&resourcev1.ResourceSliceList{}, &resourcev1.DeviceClassList{}} {
		t.Run(reflect.TypeOf(failing).Elem().Name(), func(t *testing.T) {
			c := fake.NewClientBuilder().
				WithScheme(parityScheme(t, true)).
				WithObjects(parityNodeObjects()...).
				WithInterceptorFuncs(interceptor.Funcs{
					List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
						if reflect.TypeOf(list) == reflect.TypeOf(failing) {
							return denied
						}
						return c.List(ctx, list, opts...)
					},
				}).
				Build()

			inventory, err := ListNodeInventory(context.Background(), c, true)
			if err != nil {
				t.Fatalf("ListNodeInventory() error = %v, want only DRAErr", err)
			}
			if !errors.Is(inventory.DRAErr, denied) || len(inventory.Nodes) != len(noDRAParityNodes()) || inventory.DRADevices != nil {
				t.Fatalf("inventory = %+v, want every node, no DRA devices and DRAErr", inventory)
			}

			spec := aimv1alpha2.AIMProfileSpecCommon{
				AcceleratorType:  aimv1alpha1.AcceleratorTypeGPU,
				AcceleratorModel: "MI300X",
				AcceleratorCount: 1,
			}
			got, status := profileParityResult(t, inventory, spec)
			if got.MatchingNodes != 2 {
				t.Errorf("MatchingNodes = %d, want the 2 device-plugin matches", got.MatchingNodes)
			}
			if status.MatchingNodesByAllocation != nil {
				t.Errorf("MatchingNodesByAllocation = %+v, want unset while the DRA count is unknown", status.MatchingNodesByAllocation)
			}
			last := got.ComponentHealth[len(got.ComponentHealth)-1]
			if last.Component != draDevicesComponent || last.Reason != draDeviceListFailedReason {
				t.Errorf("component health = %+v, want a %s component", got.ComponentHealth, draDevicesComponent)
			}
			health := appendDRADevicesHealth(nil, inventory.DRAErr)
			if len(health) != 1 || !health[0].NonBlocking {
				t.Errorf("DRA devices health = %+v, want one non-blocking component", health)
			}

			cm := controllerutils.NewConditionManager([]metav1.Condition{{Type: draDevicesReadyCondition, Status: metav1.ConditionFalse}})
			clearRecoveredDRADevicesCondition(cm, nil)
			if cm.Get(draDevicesReadyCondition) != nil {
				t.Errorf("%s stays after the DRA devices can be read again", draDevicesReadyCondition)
			}
		})
	}
}
