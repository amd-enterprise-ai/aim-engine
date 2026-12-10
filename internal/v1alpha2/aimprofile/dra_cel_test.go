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
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/ext"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/yaml"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
)

// The ResourceSlices the ROCm GPU DRA driver publishes, shared with the fake
// GPU fleet's tests.
const draDriverSliceDir = "../../../hack/fakegpu/testdata"

// celDeviceAttributes groups a device's attributes by domain, as the
// scheduler's CEL environment does: unqualified names belong to the driver's
// domain.
func celDeviceAttributes(driver string, d resourcev1.Device) map[string]map[string]any {
	attributes := map[string]map[string]any{driver: {}}
	for key, attr := range d.Attributes {
		domain, name := driver, string(key)
		if i := strings.Index(name, "/"); i >= 0 {
			domain, name = name[:i], name[i+1:]
		}
		var value any
		switch {
		case attr.StringValue != nil:
			value = *attr.StringValue
		case attr.IntValue != nil:
			value = *attr.IntValue
		case attr.BoolValue != nil:
			value = *attr.BoolValue
		case attr.VersionValue != nil:
			value = *attr.VersionValue
		default:
			continue
		}
		if attributes[domain] == nil {
			attributes[domain] = map[string]any{}
		}
		attributes[domain][name] = value
	}
	return attributes
}

func loadDRADriverSlices(t *testing.T) []resourcev1.ResourceSlice {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(draDriverSliceDir, "*.yaml"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no ResourceSlices in %s: %v", draDriverSliceDir, err)
	}
	slices := make([]resourcev1.ResourceSlice, 0, len(paths)+1)
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var slice resourcev1.ResourceSlice
		if err := yaml.UnmarshalStrict(raw, &slice); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		slices = append(slices, slice)
	}
	// Shapes the fixtures lack: a whole GPU in another memory mode, a
	// partition profile published empty, a domain-qualified attribute,
	// device IDs in other spellings, and missing attributes.
	str := func(s string) resourcev1.DeviceAttribute { return resourcev1.DeviceAttribute{StringValue: ptr.To(s)} }
	slices = append(slices, resourcev1.ResourceSlice{
		Spec: resourcev1.ResourceSliceSpec{
			Driver:   constants.AMDGPUDRADriverName,
			NodeName: ptr.To("synthetic"),
			Pool:     resourcev1.ResourcePool{Name: "synthetic", Generation: 1, ResourceSliceCount: 1},
			Devices: []resourcev1.Device{
				{Name: "spx-nps2", Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
					"deviceID": str("0x74a1"), "type": str(DRADeviceTypeGPU), "partitionProfile": str("spx_nps2"),
				}},
				{Name: "empty-profile", Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
					"deviceID": str("0x74a5"), "type": str(DRADeviceTypeGPU), "partitionProfile": str(""),
				}},
				{Name: "qualified", Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
					constants.AMDGPUDRADriverName + "/deviceID": str("0x75a3"),
					"type":             str(DRADeviceTypePartition),
					"partitionProfile": str("dpx_nps2"),
				}},
				{Name: "upper-case-id", Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
					"deviceID": str("0X74A1"), "type": str(DRADeviceTypeGPU), "partitionProfile": str("spx_nps1"),
				}},
				{Name: "unprefixed-id", Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
					"deviceID": str("74a5"), "type": str(DRADeviceTypePartition), "partitionProfile": str("cpx_nps4"),
				}},
				{Name: "no-type", Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
					"deviceID": str("0x74a1"), "partitionProfile": str("spx_nps1"),
				}},
				{Name: "no-device-id", Attributes: map[resourcev1.QualifiedName]resourcev1.DeviceAttribute{
					"type": str(DRADeviceTypeGPU),
				}},
				{Name: "no-attributes"},
			},
		},
	})
	return slices
}

// The CEL selector of a DRA claim must accept exactly the devices that the
// node matcher counts, or a profile reports matching DRA nodes that its
// claims can't be allocated on.
func TestDRAClaimSelectorAgreesWithNodeMatcher(t *testing.T) {
	// The scheduler's CEL environment includes the strings extension, as
	// Kubernetes' base CEL environment does.
	env, err := cel.NewEnv(
		ext.Strings(ext.StringsVersion(2)),
		cel.Variable("device", cel.MapType(cel.StringType, cel.DynType)),
	)
	if err != nil {
		t.Fatal(err)
	}

	models := []string{"", gpuFamilyModel}
	seen := map[string]bool{}
	for _, model := range amdGPUModelsByDeviceID {
		if !seen[model] {
			seen[model] = true
			models = append(models, model)
		}
	}
	sort.Strings(models[2:])
	partitionings := []string{"", PartitioningModeUnpartitioned, PartitioningModePartitioned, "SPX-NPS1", "CPX-NPS4", "DPX-NPS2"}

	slices := loadDRADriverSlices(t)
	var accepted int
	for _, model := range models {
		for _, partitioning := range partitionings {
			req := newDRARequirement(aimv1alpha1.AcceleratorTypeGPU, aimv1alpha1.AcceleratorVendorAMD, model, partitioning, nil)
			selector := req.celSelector()
			ast, issues := env.Compile(selector)
			if issues.Err() != nil {
				t.Fatalf("model %q, partitioning %q: compile %s: %v", model, partitioning, selector, issues.Err())
			}
			program, err := env.Program(ast)
			if err != nil {
				t.Fatal(err)
			}
			for i := range slices {
				slice := &slices[i]
				// The fixtures share a node name, so each is read on its own.
				devices := BuildNodeInventory(nil, slices[i:i+1]).DRADevices[*slice.Spec.NodeName]
				for j, device := range slice.Spec.Devices {
					out, _, err := program.Eval(map[string]any{"device": map[string]any{
						"driver":     slice.Spec.Driver,
						"attributes": celDeviceAttributes(slice.Spec.Driver, device),
					}})
					if err != nil {
						t.Fatalf("model %q, partitioning %q, device %s/%s: evaluate %s: %v",
							model, partitioning, *slice.Spec.NodeName, device.Name, selector, err)
					}
					celMatch := out.Value() == true
					if goMatch := req.matchesDevice(devices[j]); celMatch != goMatch {
						t.Errorf("model %q, partitioning %q, device %s/%s %+v: CEL selector %t, node matcher %t\nselector: %s",
							model, partitioning, *slice.Spec.NodeName, device.Name, devices[j], celMatch, goMatch, selector)
					}
					if celMatch {
						accepted++
					}
				}
			}
		}
	}
	if accepted == 0 {
		t.Fatal("no selector accepted any device; the comparison checks nothing")
	}
}
