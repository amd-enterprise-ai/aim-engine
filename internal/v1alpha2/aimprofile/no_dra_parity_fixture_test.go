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
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
)

// noDRAParityNodes is a device-plugin cluster: whole GPUs, partitioned GPUs,
// a node with mixed GPU models, a node too small for its GPUs, a node whose
// GPUs are labelled but not yet advertised, and a CPU node. They are sorted by
// name, the order the client lists them in, because only the first mismatches
// are recorded.
func noDRAParityNodes() []corev1.Node {
	capacity := func(cpu string, gpus string) corev1.ResourceList {
		list := corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse(cpu),
			corev1.ResourceMemory: resource.MustParse("1536Gi"),
		}
		if gpus != "" {
			list["amd.com/gpu"] = resource.MustParse(gpus)
		}
		return list
	}
	amd := func(extra map[string]string) map[string]string {
		labels := map[string]string{AcceleratorVendorLabelPrefix + "GPU.AMD": "8"}
		for k, v := range extra {
			labels[k] = v
		}
		return labels
	}
	return []corev1.Node{
		makeNode("cpu", map[string]string{AcceleratorLabelPrefix + "EPYC_9965": "1"}, capacity("192", "")),
		makeNode("mi300x", amd(map[string]string{
			AcceleratorLabelPrefix + "MI300X":                         "8",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "8",
		}), capacity("192", "8")),
		makeNode("mi300x-cpx", amd(map[string]string{
			AcceleratorLabelPrefix + "MI300X":          "8",
			PartitioningSchemeLabelPrefix + "CPX-NPS4": "64",
		}), capacity("192", "64")),
		makeNode("mi300x-no-gpu-resource", amd(map[string]string{
			AcceleratorLabelPrefix + "MI300X":                         "8",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "8",
		}), capacity("192", "")),
		makeNode("mi300x-small", amd(map[string]string{
			AcceleratorLabelPrefix + "MI300X":                         "8",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "8",
		}), capacity("2", "8")),
		makeNode("mi355x", amd(map[string]string{
			AcceleratorLabelPrefix + "MI355X":                         "8",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "8",
		}), capacity("192", "8")),
		makeNode("mixed", amd(map[string]string{
			AcceleratorLabelPrefix + "MI350P":                         "4",
			AcceleratorLabelPrefix + "R9700":                          "2",
			MixedModelsLabelPrefix + "GPU":                            "2",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "6",
		}), capacity("192", "6")),
	}
}

type noDRAParityCase struct {
	Name string
	Spec aimv1alpha2.AIMProfileSpecCommon
}

func noDRAParityCases() []noDRAParityCase {
	gpu := func(vendor aimv1alpha1.AcceleratorVendor, model string, count int32, partitioning string) aimv1alpha2.AIMProfileSpecCommon {
		return aimv1alpha2.AIMProfileSpecCommon{
			AcceleratorType:             aimv1alpha1.AcceleratorTypeGPU,
			AcceleratorVendor:           vendor,
			AcceleratorModel:            model,
			AcceleratorCount:            count,
			AcceleratorPartitioningMode: partitioning,
		}
	}
	return []noDRAParityCase{
		{"MI300X x1", gpu("", "MI300X", 1, "")},
		{"MI300X x8", gpu("", "MI300X", 8, "")},
		{"MI300X x9", gpu("", "MI300X", 9, "")},
		{"MI300X CPX-NPS4 x4", gpu("", "MI300X", 4, "cpx-nps4")},
		{"MI300X partitioned x8", gpu("", "MI300X", 8, "partitioned")},
		{"MI355X x8", gpu(aimv1alpha1.AcceleratorVendorAMD, "MI355X", 8, "")},
		{"R9700 x2 on the mixed node", gpu("", "R9700", 2, "")},
		{"AMD vendor-only x4", gpu(aimv1alpha1.AcceleratorVendorAMD, "", 4, "")},
		{"GPU family x8", gpu("", "GPU", 8, "")},
		{"NVIDIA H100 x1", gpu(aimv1alpha1.AcceleratorVendorNVIDIA, "H100", 1, "")},
		{"EPYC CPU", aimv1alpha2.AIMProfileSpecCommon{
			AcceleratorType:  aimv1alpha1.AcceleratorTypeCPU,
			AcceleratorModel: "EPYC_9965",
		}},
	}
}

// noDRAParityResult is what a profile reports about the nodes it matches.
type noDRAParityResult struct {
	MatchingNodes        int32
	OmittedMismatches    int32
	NodeMismatches       []NodeMismatch
	ResolvedNodeAffinity *corev1.NodeAffinity
	Conditions           []noDRAParityCondition
	ComponentHealth      []noDRAParityHealth
}

type noDRAParityCondition struct {
	Type, Status, Reason, Message string
}

type noDRAParityHealth struct {
	Component, State, Reason, Message string
}

func newNoDRAParityResult(
	match NodeMatchResult,
	status *aimv1alpha2.AIMProfileStatus,
	conditions []metav1.Condition,
	health []controllerutils.ComponentHealth,
) noDRAParityResult {
	result := noDRAParityResult{
		MatchingNodes:        status.MatchingNodes,
		OmittedMismatches:    int32(match.OmittedMismatches),
		NodeMismatches:       match.NodeMismatches,
		ResolvedNodeAffinity: status.ResolvedNodeAffinity,
	}
	for _, c := range conditions {
		result.Conditions = append(result.Conditions, noDRAParityCondition{
			Type: c.Type, Status: string(c.Status), Reason: c.Reason, Message: c.Message,
		})
	}
	for _, h := range health {
		result.ComponentHealth = append(result.ComponentHealth, noDRAParityHealth{
			Component: h.Component, State: string(h.State), Reason: h.Reason, Message: h.Message,
		})
	}
	return result
}
