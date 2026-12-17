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

package aimprofile

import (
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
)

func makeNode(name string, labels map[string]string, allocatable corev1.ResourceList) corev1.Node {
	return corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: labels},
		Status:     corev1.NodeStatus{Allocatable: allocatable},
	}
}

func TestMatchNodes(t *testing.T) {
	mi300xNode := makeNode("gpu-node-1",
		map[string]string{
			AcceleratorLabelPrefix + "MI300X":                         "",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "4",
		},
		corev1.ResourceList{
			"amd.com/gpu":         resource.MustParse("4"),
			corev1.ResourceCPU:    resource.MustParse("64"),
			corev1.ResourceMemory: resource.MustParse("512Gi"),
		},
	)
	mi325xNode := makeNode("gpu-node-2",
		map[string]string{
			AcceleratorLabelPrefix + "MI325X":                         "",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "8",
		},
		corev1.ResourceList{
			"amd.com/gpu":         resource.MustParse("8"),
			corev1.ResourceCPU:    resource.MustParse("128"),
			corev1.ResourceMemory: resource.MustParse("1024Gi"),
		},
	)
	cpuNode := makeNode("cpu-node",
		map[string]string{},
		corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("32"),
			corev1.ResourceMemory: resource.MustParse("256Gi"),
		},
	)
	epyc9965Node := makeNode("epyc-9965-node",
		map[string]string{
			AcceleratorLabelPrefix + "EPYC_9965": "192",
		},
		corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("192"),
			corev1.ResourceMemory: resource.MustParse("1536Gi"),
		},
	)
	epycZen5Node := makeNode("epyc-zen5-node",
		map[string]string{
			AcceleratorLabelPrefix + "EPYC_ZEN5": "128",
		},
		corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("128"),
			corev1.ResourceMemory: resource.MustParse("1024Gi"),
		},
	)
	epycZen4Node := makeNode("epyc-zen4-node",
		map[string]string{
			AcceleratorLabelPrefix + "EPYC_ZEN4": "96",
		},
		corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("96"),
			corev1.ResourceMemory: resource.MustParse("768Gi"),
		},
	)

	tests := []struct {
		name              string
		nodes             []corev1.Node
		accelType         aimv1alpha1.AcceleratorType
		accelModel        string
		partitioningMode  string
		resolvedResources *corev1.ResourceRequirements
		wantMatching      int32
		wantAffinity      bool
	}{
		{
			name:              "MI300X with count=1 matches one node",
			nodes:             []corev1.Node{mi300xNode, mi325xNode, cpuNode},
			accelType:         aimv1alpha1.AcceleratorTypeGPU,
			accelModel:        "MI300X",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeGPU, 1, nil, "MI300X", nil),
			wantMatching:      1,
			wantAffinity:      true,
		},
		{
			name:              "MI325X with count=8 matches one node",
			nodes:             []corev1.Node{mi300xNode, mi325xNode},
			accelType:         aimv1alpha1.AcceleratorTypeGPU,
			accelModel:        "MI325X",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeGPU, 8, nil, "MI325X", nil),
			wantMatching:      1,
			wantAffinity:      true,
		},
		{
			name:              "count exceeds node capacity matches zero",
			nodes:             []corev1.Node{mi300xNode},
			accelType:         aimv1alpha1.AcceleratorTypeGPU,
			accelModel:        "MI300X",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeGPU, 8, nil, "MI300X", nil),
			wantMatching:      0,
			wantAffinity:      true,
		},
		{
			// Kind / labels-only path: node carries the accelerator label but
			// no device plugin is reporting amd.com/gpu in Allocatable. The
			// label is treated as authoritative so the profile can still go
			// Ready; kubelet would reject pod admission for real if the label
			// were lying.
			name: "label present but resource missing from Allocatable still matches",
			nodes: []corev1.Node{
				makeNode("kind-gpu-node",
					map[string]string{
						AcceleratorLabelPrefix + "MI300X":                         "8",
						PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "8",
					},
					corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("16"),
						corev1.ResourceMemory: resource.MustParse("32Gi"),
					},
				),
			},
			accelType:         aimv1alpha1.AcceleratorTypeGPU,
			accelModel:        "MI300X",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeGPU, 1, nil, "MI300X", nil),
			wantMatching:      1,
			wantAffinity:      true,
		},
		{
			name:       "explicit resource override takes precedence",
			nodes:      []corev1.Node{mi300xNode, mi325xNode, cpuNode},
			accelType:  aimv1alpha1.AcceleratorTypeGPU,
			accelModel: "MI300X",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeGPU, 2, &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{"amd.com/gpu": resource.MustParse("1")},
			}, "MI300X", nil),
			wantMatching: 1,
			wantAffinity: true,
		},
		{
			name:              "empty model matches all nodes",
			nodes:             []corev1.Node{mi300xNode, cpuNode},
			accelModel:        "",
			resolvedResources: nil,
			wantMatching:      2,
			wantAffinity:      false,
		},
		{
			name:              "unknown GPU model matches zero nodes",
			nodes:             []corev1.Node{mi300xNode, mi325xNode},
			accelType:         aimv1alpha1.AcceleratorTypeGPU,
			accelModel:        "H100",
			resolvedResources: nil,
			wantMatching:      0,
			wantAffinity:      true,
		},
		{
			name:              "empty node list matches zero",
			nodes:             []corev1.Node{},
			accelType:         aimv1alpha1.AcceleratorTypeGPU,
			accelModel:        "MI300X",
			resolvedResources: nil,
			wantMatching:      0,
			wantAffinity:      true,
		},
		{
			name:              "EPYC_9965 matches only EPYC_9965 node",
			nodes:             []corev1.Node{mi300xNode, epyc9965Node, epycZen5Node, cpuNode},
			accelType:         aimv1alpha1.AcceleratorTypeCPU,
			accelModel:        "EPYC_9965",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeCPU, 188, nil, "EPYC_9965", map[string]string{"VLLM_CPU_KVCACHE_SPACE": "80"}),
			wantMatching:      1,
			wantAffinity:      true,
		},
		{
			name:              "EPYC_ZEN5 matches only EPYC_ZEN5 node",
			nodes:             []corev1.Node{mi300xNode, epyc9965Node, epycZen5Node, epycZen4Node},
			accelType:         aimv1alpha1.AcceleratorTypeCPU,
			accelModel:        "EPYC_ZEN5",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeCPU, 124, nil, "EPYC_ZEN5", map[string]string{"VLLM_CPU_KVCACHE_SPACE": "40"}),
			wantMatching:      1,
			wantAffinity:      true,
		},
		{
			name:              "EPYC_ZEN4 matches only EPYC_ZEN4 node",
			nodes:             []corev1.Node{epyc9965Node, epycZen5Node, epycZen4Node},
			accelType:         aimv1alpha1.AcceleratorTypeCPU,
			accelModel:        "EPYC_ZEN4",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeCPU, 64, nil, "EPYC_ZEN4", map[string]string{"VLLM_CPU_KVCACHE_SPACE": "30"}),
			wantMatching:      1,
			wantAffinity:      true,
		},
		{
			name:              "EPYC_9965 CPU count exceeds node capacity matches zero",
			nodes:             []corev1.Node{epyc9965Node},
			accelType:         aimv1alpha1.AcceleratorTypeCPU,
			accelModel:        "EPYC_9965",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeCPU, 256, nil, "EPYC_9965", nil),
			wantMatching:      0,
			wantAffinity:      true,
		},
		{
			name:              "EPYC_9965 does not match GPU nodes",
			nodes:             []corev1.Node{mi300xNode, mi325xNode},
			accelType:         aimv1alpha1.AcceleratorTypeCPU,
			accelModel:        "EPYC_9965",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeCPU, 188, nil, "EPYC_9965", nil),
			wantMatching:      0,
			wantAffinity:      true,
		},
		{
			name:              "EPYC_9965 no partition constraint matches node without partition labels",
			nodes:             []corev1.Node{epyc9965Node},
			accelType:         aimv1alpha1.AcceleratorTypeCPU,
			accelModel:        "EPYC_9965",
			partitioningMode:  "unpartitioned",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeCPU, 96, nil, "EPYC_9965", nil),
			wantMatching:      1,
			wantAffinity:      true,
		},
		{
			name: "EPYC_ZEN5 label-only node without Allocatable CPU still matches",
			nodes: []corev1.Node{
				makeNode("zen5-label-only",
					map[string]string{AcceleratorLabelPrefix + "EPYC_ZEN5": "128"},
					corev1.ResourceList{
						corev1.ResourceMemory: resource.MustParse("512Gi"),
					},
				),
			},
			accelType:         aimv1alpha1.AcceleratorTypeCPU,
			accelModel:        "EPYC_ZEN5",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeCPU, 128, nil, "EPYC_ZEN5", nil),
			wantMatching:      1,
			wantAffinity:      true,
		},
		{
			name:              "mixed GPU and EPYC nodes only EPYC matches CPU profile",
			nodes:             []corev1.Node{mi300xNode, mi325xNode, epyc9965Node, epycZen5Node, epycZen4Node, cpuNode},
			accelType:         aimv1alpha1.AcceleratorTypeCPU,
			accelModel:        "EPYC_9965",
			resolvedResources: ResolveResources(aimv1alpha1.AcceleratorTypeCPU, 96, nil, "EPYC_9965", nil),
			wantMatching:      1,
			wantAffinity:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := MatchNodes(tt.nodes, tt.accelType, tt.accelModel, tt.partitioningMode, tt.resolvedResources)
			if result.MatchingNodes != tt.wantMatching {
				t.Errorf("MatchingNodes = %d, want %d", result.MatchingNodes, tt.wantMatching)
			}
			if tt.wantAffinity && result.NodeAffinity == nil {
				t.Error("expected NodeAffinity to be non-nil")
			}
			if !tt.wantAffinity && result.NodeAffinity != nil {
				t.Error("expected NodeAffinity to be nil")
			}
		})
	}
}

func TestBuildNodeAffinity(t *testing.T) {
	tests := []struct {
		name             string
		accelType        aimv1alpha1.AcceleratorType
		accelModel       string
		partitioningMode string
		wantNil          bool
		wantExprs        int
		// wantPartitionKey/Op assert the partition term (second expr) when present.
		wantPartitionKey string
		wantPartitionOp  corev1.NodeSelectorOperator
	}{
		{
			name:       "empty model returns nil",
			accelModel: "",
			wantNil:    true,
		},
		{
			name:             "gpu model with default mode produces model + default partition + mixed-models terms",
			accelType:        aimv1alpha1.AcceleratorTypeGPU,
			accelModel:       "MI300X",
			partitioningMode: "unpartitioned",
			wantExprs:        3,
			wantPartitionKey: PartitioningSchemeLabelPrefix + PartitioningSchemeDefault,
			wantPartitionOp:  corev1.NodeSelectorOpExists,
		},
		{
			name:             "gpu model with partitioned mode produces default DoesNotExist term",
			accelType:        aimv1alpha1.AcceleratorTypeGPU,
			accelModel:       "MI300X",
			partitioningMode: "partitioned",
			wantExprs:        3,
			wantPartitionKey: PartitioningSchemeLabelPrefix + PartitioningSchemeDefault,
			wantPartitionOp:  corev1.NodeSelectorOpDoesNotExist,
		},
		{
			name:             "gpu model with specific scheme produces scheme Exists term",
			accelType:        aimv1alpha1.AcceleratorTypeGPU,
			accelModel:       "MI300X",
			partitioningMode: "CPX-NPS4",
			wantExprs:        3,
			wantPartitionKey: PartitioningSchemeLabelPrefix + "CPX-NPS4",
			wantPartitionOp:  corev1.NodeSelectorOpExists,
		},
		{
			name:       "EPYC_9965 cpu model gets no partition term",
			accelType:  aimv1alpha1.AcceleratorTypeCPU,
			accelModel: "EPYC_9965",
			wantExprs:  1,
		},
		{
			name:       "EPYC_ZEN5 cpu model gets no partition term",
			accelType:  aimv1alpha1.AcceleratorTypeCPU,
			accelModel: "EPYC_ZEN5",
			wantExprs:  1,
		},
		{
			name:       "EPYC_ZEN4 cpu model gets no partition term",
			accelType:  aimv1alpha1.AcceleratorTypeCPU,
			accelModel: "EPYC_ZEN4",
			wantExprs:  1,
		},
		{
			name:             "EPYC_9965 ignores partitioning mode",
			accelType:        aimv1alpha1.AcceleratorTypeCPU,
			accelModel:       "EPYC_9965",
			partitioningMode: "CPX-NPS4",
			wantExprs:        1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := BuildNodeAffinity(tt.accelType, tt.accelModel, tt.partitioningMode)
			if tt.wantNil {
				if result != nil {
					t.Fatal("expected nil NodeAffinity")
				}
				return
			}
			if result == nil {
				t.Fatal("expected non-nil NodeAffinity")
			}
			req := result.RequiredDuringSchedulingIgnoredDuringExecution
			if req == nil {
				t.Fatal("expected RequiredDuringSchedulingIgnoredDuringExecution")
			}
			if len(req.NodeSelectorTerms) != 1 {
				t.Errorf("terms = %d, want 1", len(req.NodeSelectorTerms))
			}
			exprs := req.NodeSelectorTerms[0].MatchExpressions
			if len(exprs) != tt.wantExprs {
				t.Fatalf("expressions = %d, want %d", len(exprs), tt.wantExprs)
			}
			// First expression is always the model term.
			if exprs[0].Operator != corev1.NodeSelectorOpExists {
				t.Errorf("model operator = %q, want Exists", exprs[0].Operator)
			}
			if wantKey := AcceleratorLabelPrefix + tt.accelModel; exprs[0].Key != wantKey {
				t.Errorf("model key = %q, want %q", exprs[0].Key, wantKey)
			}
			if tt.wantPartitionKey != "" {
				if exprs[1].Key != tt.wantPartitionKey {
					t.Errorf("partition key = %q, want %q", exprs[1].Key, tt.wantPartitionKey)
				}
				if exprs[1].Operator != tt.wantPartitionOp {
					t.Errorf("partition operator = %q, want %q", exprs[1].Operator, tt.wantPartitionOp)
				}
			}
			hasMixedModelsTerm := false
			for _, expr := range exprs {
				if expr.Key == MixedModelsLabelPrefix+"GPU" {
					hasMixedModelsTerm = expr.Operator == corev1.NodeSelectorOpDoesNotExist
				}
			}
			if wantMixed := tt.accelType == aimv1alpha1.AcceleratorTypeGPU; hasMixedModelsTerm != wantMixed {
				t.Errorf("mixed-models DoesNotExist term present = %v, want %v", hasMixedModelsTerm, wantMixed)
			}
		})
	}
}

func TestBuildNodeAffinity_GPUWithoutModelExcludesMixedModelNodes(t *testing.T) {
	result := BuildNodeAffinity(aimv1alpha1.AcceleratorTypeGPU, "", "unpartitioned")
	if result == nil {
		t.Fatal("expected non-nil NodeAffinity for a GPU profile without a model")
	}
	want := []corev1.NodeSelectorRequirement{{
		Key:      MixedModelsLabelPrefix + "GPU",
		Operator: corev1.NodeSelectorOpDoesNotExist,
	}}
	got := result.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchExpressions
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("expressions = %#v, want %#v", got, want)
	}
}

func TestBuildNodeAffinity_DeterministicOutput(t *testing.T) {
	first := BuildNodeAffinity(aimv1alpha1.AcceleratorTypeGPU, "MI300X", "none")

	for i := 0; i < 20; i++ {
		result := BuildNodeAffinity(aimv1alpha1.AcceleratorTypeGPU, "MI300X", "none")
		exprs := result.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchExpressions
		firstExprs := first.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchExpressions
		if exprs[0].Key != firstExprs[0].Key {
			t.Fatalf("iteration %d: key = %q, want %q (non-deterministic)", i, exprs[0].Key, firstExprs[0].Key)
		}
		if exprs[0].Operator != firstExprs[0].Operator {
			t.Fatalf("iteration %d: operator = %q, want %q (non-deterministic)", i, exprs[0].Operator, firstExprs[0].Operator)
		}
	}
}

func TestFormatHardwareSummary(t *testing.T) {
	tests := []struct {
		name       string
		accelModel string
		accelCount int32
		want       string
	}{
		{"single GPU", "MI300X", 1, "1 x MI300X"},
		{"multiple GPUs", "MI300X", 4, "4 x MI300X"},
		{"no model no count", "", 0, "CPU"},
		{"model without count", "MI300X", 0, "MI300X"},
		{"CPU accelerator with model and count", "EPYC_9965", 96, "96 x EPYC_9965"},
		{"CPU accelerator model only", "EPYC_9965", 0, "EPYC_9965"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := FormatHardwareSummary(tt.accelModel, tt.accelCount)
			if got != tt.want {
				t.Errorf("FormatHardwareSummary() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractVersionFromImage(t *testing.T) {
	tests := []struct {
		image string
		want  string
	}{
		{"registry.io/aim-qwen:0.8.5", "0.8.5"},
		{"registry.io/aim-qwen:latest", "latest"},
		{"registry.io/aim-qwen", ""},
		{"registry.io:5000/aim-qwen:1.2.3", "1.2.3"},
		{"registry.io/aim-qwen@sha256:abc123", ""},
		// Pre-release / build-metadata suffixes survive unchanged so the
		// profile Version column reflects what's actually deployed.
		{"registry.io/aim-qwen:0.11.0-rc1", "0.11.0-rc1"},
		{"registry.io/aim-qwen:0.11-rc21", "0.11-rc21"},
		{"registry.io/aim-qwen:0.11.0+build123", "0.11.0+build123"},
		{"registry.io/aim-qwen:v0.11.2", "v0.11.2"},
		{"registry.io/aim-qwen:2026.8.0-preview", "2026.8.0-preview"},
		{"registry.io/aim-qwen:2026.8.0-rc1", "2026.8.0-rc1"},
		{"registry.io/aim-qwen:2026.8.0", "2026.8.0"},
	}

	for _, tt := range tests {
		t.Run(tt.image, func(t *testing.T) {
			got := ExtractVersionFromImage(tt.image)
			if got != tt.want {
				t.Errorf("ExtractVersionFromImage(%q) = %q, want %q", tt.image, got, tt.want)
			}
		})
	}
}

func TestHasAcceleratorRequirement(t *testing.T) {
	tests := []struct {
		name       string
		accelModel string
		accelCount int32
		resources  *corev1.ResourceRequirements
		want       bool
	}{
		{
			name:       "has accelerator model",
			accelModel: "MI300X",
			want:       true,
		},
		{
			name: "has GPU resource requests",
			resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{"amd.com/gpu": resource.MustParse("1")},
			},
			want: true,
		},
		{
			name: "CPU-only resources",
			resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("4"),
					corev1.ResourceMemory: resource.MustParse("32Gi"),
				},
			},
			want: false,
		},
		{
			name: "no requirements",
			want: false,
		},
		{
			name:       "count only (no model)",
			accelCount: 4,
			want:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HasAcceleratorRequirement(tt.accelModel, tt.accelCount, tt.resources)
			if got != tt.want {
				t.Errorf("HasAcceleratorRequirement() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMatchNodes_NilLabelsNode(t *testing.T) {
	node := corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "bare-node"},
		Status: corev1.NodeStatus{
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("32"),
				corev1.ResourceMemory: resource.MustParse("256Gi"),
			},
		},
	}

	result := MatchNodes([]corev1.Node{node}, aimv1alpha1.AcceleratorTypeGPU, "MI300X", "none", nil)
	if result.MatchingNodes != 0 {
		t.Errorf("expected 0 matching nodes for node with nil Labels, got %d", result.MatchingNodes)
	}
}

func TestResolveResources(t *testing.T) {
	tests := []struct {
		name             string
		accelType        aimv1alpha1.AcceleratorType
		accelCount       int32
		resources        *corev1.ResourceRequirements
		acceleratorModel string
		engineEnv        map[string]string
		wantNil          bool
		wantGPU          string
		wantCPU          string
		wantMemory       string
		wantMemoryLimit  string
	}{
		{
			name:            "GPU count injects device and host resource defaults",
			accelType:       aimv1alpha1.AcceleratorTypeGPU,
			accelCount:      4,
			wantGPU:         "4",
			wantCPU:         "16",
			wantMemory:      "128Gi",
			wantMemoryLimit: "192Gi",
		},
		{
			name:       "CPU count injected",
			accelType:  aimv1alpha1.AcceleratorTypeCPU,
			accelCount: 96,
			wantCPU:    "96",
		},
		{
			name:       "explicit resources override derived count",
			accelType:  aimv1alpha1.AcceleratorTypeGPU,
			accelCount: 4,
			resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{"amd.com/gpu": resource.MustParse("2")},
			},
			wantGPU:         "2",
			wantCPU:         "16",
			wantMemory:      "128Gi",
			wantMemoryLimit: "192Gi",
		},
		{
			name:       "count merged with cpu/memory resources",
			accelType:  aimv1alpha1.AcceleratorTypeGPU,
			accelCount: 1,
			resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("8"),
					corev1.ResourceMemory: resource.MustParse("64Gi"),
				},
			},
			wantGPU:         "1",
			wantCPU:         "8",
			wantMemory:      "64Gi",
			wantMemoryLimit: "64Gi",
		},
		{
			name:       "explicit GPU memory limit preserves override",
			accelType:  aimv1alpha1.AcceleratorTypeGPU,
			accelCount: 1,
			resources: &corev1.ResourceRequirements{
				Limits: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("96Gi"),
				},
			},
			wantGPU:         "1",
			wantCPU:         "4",
			wantMemory:      "32Gi",
			wantMemoryLimit: "96Gi",
		},
		{
			name: "nil type nil count with resources passes through",
			resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4")},
			},
			wantCPU: "4",
		},
		{
			name:    "no type no count no resources returns nil",
			wantNil: true,
		},
		{
			name:       "zero count with no resources returns nil",
			accelType:  aimv1alpha1.AcceleratorTypeGPU,
			accelCount: 0,
			wantNil:    true,
		},
		{
			name:       "count without type returns nil (unknown type cannot derive resource)",
			accelCount: 4,
			wantNil:    true,
		},
		{
			name:             "EPYC_9965 derives memory from VLLM_CPU_KVCACHE_SPACE",
			accelType:        aimv1alpha1.AcceleratorTypeCPU,
			accelCount:       188,
			acceleratorModel: "EPYC_9965",
			engineEnv:        map[string]string{"VLLM_CPU_KVCACHE_SPACE": "80"},
			wantCPU:          "188",
			wantMemory:       "160Gi",
			wantMemoryLimit:  "160Gi",
		},
		{
			name:             "EPYC_9965 without VLLM_CPU_KVCACHE_SPACE uses default memory",
			accelType:        aimv1alpha1.AcceleratorTypeCPU,
			accelCount:       188,
			acceleratorModel: "EPYC_9965",
			wantCPU:          "188",
			wantMemory:       "120Gi",
			wantMemoryLimit:  "120Gi",
		},
		{
			name:             "EPYC_ZEN5 derives memory from VLLM_CPU_KVCACHE_SPACE",
			accelType:        aimv1alpha1.AcceleratorTypeCPU,
			accelCount:       124,
			acceleratorModel: "EPYC_ZEN5",
			engineEnv:        map[string]string{"VLLM_CPU_KVCACHE_SPACE": "40"},
			wantCPU:          "124",
			wantMemory:       "80Gi",
			wantMemoryLimit:  "80Gi",
		},
		{
			name:             "EPYC with explicit spec.resources memory preserves override",
			accelType:        aimv1alpha1.AcceleratorTypeCPU,
			accelCount:       188,
			acceleratorModel: "EPYC_9965",
			engineEnv:        map[string]string{"VLLM_CPU_KVCACHE_SPACE": "80"},
			resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceMemory: resource.MustParse("256Gi"),
				},
			},
			wantCPU:    "188",
			wantMemory: "256Gi",
		},
		{
			name:             "non-EPYC CPU profile does not derive memory",
			accelType:        aimv1alpha1.AcceleratorTypeCPU,
			accelCount:       32,
			acceleratorModel: "GENERIC_CPU",
			engineEnv:        map[string]string{"VLLM_CPU_KVCACHE_SPACE": "40"},
			wantCPU:          "32",
		},
		{
			name:             "GPU profile ignores EPYC memory derivation and uses GPU defaults",
			accelType:        aimv1alpha1.AcceleratorTypeGPU,
			accelCount:       4,
			acceleratorModel: "EPYC_FAKE_GPU",
			engineEnv:        map[string]string{"VLLM_CPU_KVCACHE_SPACE": "80"},
			wantGPU:          "4",
			wantCPU:          "16",
			wantMemory:       "128Gi",
			wantMemoryLimit:  "192Gi",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resolved := ResolveResources(tt.accelType, tt.accelCount, tt.resources, tt.acceleratorModel, tt.engineEnv)
			if tt.wantNil {
				if resolved != nil {
					t.Fatalf("expected nil, got %v", resolved)
				}
				return
			}
			if resolved == nil {
				if tt.wantGPU != "" || tt.wantCPU != "" || tt.wantMemory != "" {
					t.Fatal("expected non-nil resolved resources")
				}
				return
			}
			if tt.wantGPU != "" {
				qty, ok := resolved.Requests[corev1.ResourceName("amd.com/gpu")]
				if !ok {
					t.Errorf("expected amd.com/gpu in resolved requests")
				} else if qty.String() != tt.wantGPU {
					t.Errorf("amd.com/gpu = %q, want %q", qty.String(), tt.wantGPU)
				}
			}
			if tt.wantCPU != "" {
				qty, ok := resolved.Requests[corev1.ResourceCPU]
				if !ok {
					t.Errorf("expected cpu in resolved requests")
				} else if qty.String() != tt.wantCPU {
					t.Errorf("cpu = %q, want %q", qty.String(), tt.wantCPU)
				}
			}
			if tt.wantMemory != "" {
				qty, ok := resolved.Requests[corev1.ResourceMemory]
				if !ok {
					t.Errorf("expected memory in resolved requests")
				} else if qty.String() != tt.wantMemory {
					t.Errorf("memory request = %q, want %q", qty.String(), tt.wantMemory)
				}
			}
			if tt.wantMemoryLimit != "" {
				qty, ok := resolved.Limits[corev1.ResourceMemory]
				if !ok {
					t.Errorf("expected memory in resolved limits")
				} else if qty.String() != tt.wantMemoryLimit {
					t.Errorf("memory limit = %q, want %q", qty.String(), tt.wantMemoryLimit)
				}
			}
		})
	}
}

func TestResolveProfileResources_NVIDIAVendor(t *testing.T) {
	spec := aimv1alpha2.AIMProfileSpecCommon{
		AcceleratorVendor: aimv1alpha1.AcceleratorVendorNVIDIA,
		AcceleratorType:   aimv1alpha1.AcceleratorTypeGPU,
		AcceleratorCount:  2,
	}

	resolved := ResolveProfileResources(spec)
	if resolved == nil {
		t.Fatal("ResolveProfileResources returned nil")
	}
	for _, resources := range []corev1.ResourceList{resolved.Requests, resolved.Limits} {
		if got := resources[corev1.ResourceName("nvidia.com/gpu")]; got.Cmp(resource.MustParse("2")) != 0 {
			t.Fatalf("nvidia.com/gpu = %s, want 2", got.String())
		}
		if _, exists := resources[corev1.ResourceName("amd.com/gpu")]; exists {
			t.Fatalf("unexpected amd.com/gpu in %#v", resources)
		}
	}
}

func TestMatchProfileNodes_NVIDIAVendorWithoutModel(t *testing.T) {
	spec := aimv1alpha2.AIMProfileSpecCommon{
		AcceleratorVendor: aimv1alpha1.AcceleratorVendorNVIDIA,
		AcceleratorType:   aimv1alpha1.AcceleratorTypeGPU,
		AcceleratorCount:  1,
	}
	resources := ResolveProfileResources(spec)
	nodes := []corev1.Node{
		{
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
				AcceleratorVendorLabelPrefix + "GPU.NVIDIA":               "1",
				PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "1",
			}},
			Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("1"),
			}},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
				AcceleratorVendorLabelPrefix + "GPU.AMD":                  "1",
				PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "1",
			}},
			Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{
				corev1.ResourceName("amd.com/gpu"): resource.MustParse("1"),
			}},
		},
	}

	result := MatchProfileNodes(NodesOnly(nodes), spec, resources)
	if result.MatchingNodes != 1 {
		t.Fatalf("MatchingNodes = %d, want 1", result.MatchingNodes)
	}
	expressions := result.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms[0].MatchExpressions
	if len(expressions) != 3 {
		t.Fatalf("affinity expressions = %#v, want vendor + partition + mixed-models", expressions)
	}
	if expressions[0].Key != AcceleratorVendorLabelPrefix+"GPU.NVIDIA" {
		t.Fatalf("vendor affinity key = %q", expressions[0].Key)
	}
}

func TestMatchProfileNodes_ReportsResourceAndLabelMismatches(t *testing.T) {
	spec := aimv1alpha2.AIMProfileSpecCommon{
		AcceleratorVendor: aimv1alpha1.AcceleratorVendorNVIDIA,
		AcceleratorType:   aimv1alpha1.AcceleratorTypeGPU,
		AcceleratorCount:  1,
		Resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("4"),
			corev1.ResourceMemory: resource.MustParse("32Gi"),
		}},
	}
	resources := ResolveProfileResources(spec)
	node := corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "mainbox",
			Labels: map[string]string{
				AcceleratorVendorLabelPrefix + "GPU.NVIDIA":               "2",
				PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "2",
			},
		},
		Status: corev1.NodeStatus{Allocatable: corev1.ResourceList{
			corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("0"),
			corev1.ResourceCPU:                    resource.MustParse("16"),
			corev1.ResourceMemory:                 resource.MustParse("64Gi"),
		}},
	}

	result := MatchProfileNodes(NodesOnly([]corev1.Node{node}), spec, resources)
	if result.MatchingNodes != 0 {
		t.Fatalf("MatchingNodes = %d, want 0", result.MatchingNodes)
	}
	if len(result.NodeMismatches) != 1 {
		t.Fatalf("NodeMismatches = %#v, want one entry", result.NodeMismatches)
	}
	mismatch := result.NodeMismatches[0]
	if mismatch.NodeName != "mainbox" {
		t.Fatalf("NodeName = %q, want mainbox", mismatch.NodeName)
	}
	want := []string{"resource nvidia.com/gpu requested 1, allocatable 0"}
	if !reflect.DeepEqual(mismatch.Reasons, want) {
		t.Fatalf("Reasons = %#v, want %#v", mismatch.Reasons, want)
	}

	delete(node.Labels, AcceleratorVendorLabelPrefix+"GPU.NVIDIA")
	delete(node.Labels, PartitioningSchemeLabelPrefix+PartitioningSchemeDefault)
	result = MatchProfileNodes(NodesOnly([]corev1.Node{node}), spec, resources)
	want = []string{
		`required node label "feature.node.kubernetes.io/aim-accelerator.vendor.GPU.NVIDIA" is missing`,
		`required node label "feature.node.kubernetes.io/aim-accelerator.partitioning-scheme.default" is missing`,
		"resource nvidia.com/gpu requested 1, allocatable 0",
	}
	if !reflect.DeepEqual(result.NodeMismatches[0].Reasons, want) {
		t.Fatalf("Reasons = %#v, want %#v", result.NodeMismatches[0].Reasons, want)
	}
}

func TestMatchProfileNodes_ExcludesNodesWithMixedGPUModels(t *testing.T) {
	mixedNode := makeNode("mixed-gpu-node",
		map[string]string{
			AcceleratorLabelPrefix + "MI350P":                         "4",
			AcceleratorLabelPrefix + "R9700":                          "2",
			AcceleratorLabelPrefix + "EPYC_ZEN5":                      "128",
			AcceleratorVendorLabelPrefix + "GPU.AMD":                  "6",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "6",
			MixedModelsLabelPrefix + "GPU":                            "2",
		},
		corev1.ResourceList{
			"amd.com/gpu":         resource.MustParse("6"),
			corev1.ResourceCPU:    resource.MustParse("128"),
			corev1.ResourceMemory: resource.MustParse("1024Gi"),
		},
	)
	singleModelNode := makeNode("mi350p-node",
		map[string]string{
			AcceleratorLabelPrefix + "MI350P":                         "8",
			AcceleratorVendorLabelPrefix + "GPU.AMD":                  "8",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "8",
		},
		corev1.ResourceList{
			"amd.com/gpu":         resource.MustParse("8"),
			corev1.ResourceCPU:    resource.MustParse("128"),
			corev1.ResourceMemory: resource.MustParse("1024Gi"),
		},
	)
	nodes := []corev1.Node{mixedNode, singleModelNode}

	for _, model := range []string{"MI350P", "R9700"} {
		t.Run(model, func(t *testing.T) {
			spec := aimv1alpha2.AIMProfileSpecCommon{
				AcceleratorVendor: aimv1alpha1.AcceleratorVendorAMD,
				AcceleratorType:   aimv1alpha1.AcceleratorTypeGPU,
				AcceleratorModel:  model,
				AcceleratorCount:  1,
			}
			result := MatchProfileNodes(NodesOnly(nodes), spec, ResolveProfileResources(spec))
			for _, mismatch := range result.NodeMismatches {
				if mismatch.NodeName != mixedNode.Name {
					continue
				}
				if len(mismatch.Reasons) != 1 || !strings.Contains(mismatch.Reasons[0], "more than one GPU model") ||
					!strings.Contains(mismatch.Reasons[0], "AMD GPU DRA driver") {
					t.Fatalf("mixed node reasons = %#v, want only the mixed-model reason, pointing to DRA", mismatch.Reasons)
				}
				return
			}
			t.Fatalf("mixed node not reported as a mismatch: %#v", result.NodeMismatches)
		})
	}

	otherModel := aimv1alpha2.AIMProfileSpecCommon{
		AcceleratorVendor: aimv1alpha1.AcceleratorVendorAMD,
		AcceleratorType:   aimv1alpha1.AcceleratorTypeGPU,
		AcceleratorModel:  "MI300X",
		AcceleratorCount:  1,
	}
	for _, mismatch := range MatchProfileNodes(NodesOnly(nodes), otherModel, ResolveProfileResources(otherModel)).NodeMismatches {
		if reasons := strings.Join(mismatch.Reasons, "; "); strings.Contains(reasons, "more than one GPU model") {
			t.Errorf("%s reasons = %q; a node without the profile's model must not be explained by its mix of models",
				mismatch.NodeName, reasons)
		}
	}

	spec := aimv1alpha2.AIMProfileSpecCommon{
		AcceleratorVendor: aimv1alpha1.AcceleratorVendorAMD,
		AcceleratorType:   aimv1alpha1.AcceleratorTypeGPU,
		AcceleratorModel:  "MI350P",
		AcceleratorCount:  1,
	}
	if got := MatchProfileNodes(NodesOnly(nodes), spec, ResolveProfileResources(spec)).MatchingNodes; got != 1 {
		t.Fatalf("MI350P MatchingNodes = %d, want 1 (the single-model node)", got)
	}

	cpuSpec := aimv1alpha2.AIMProfileSpecCommon{
		AcceleratorType:  aimv1alpha1.AcceleratorTypeCPU,
		AcceleratorModel: "EPYC_ZEN5",
		AcceleratorCount: 32,
	}
	if got := MatchProfileNodes(NodesOnly(nodes), cpuSpec, ResolveProfileResources(cpuSpec)).MatchingNodes; got != 1 {
		t.Fatalf("CPU MatchingNodes = %d, want 1 (mixed GPU models do not affect CPU profiles)", got)
	}
}

func TestMatchProfileNodes_MixedNVIDIANodeReasonOmitsDRA(t *testing.T) {
	node := makeNode("mixed-nvidia-node",
		map[string]string{
			AcceleratorLabelPrefix + "H100":                           "4",
			AcceleratorLabelPrefix + "A100":                           "4",
			AcceleratorVendorLabelPrefix + "GPU.NVIDIA":               "8",
			PartitioningSchemeLabelPrefix + PartitioningSchemeDefault: "8",
			MixedModelsLabelPrefix + "GPU":                            "2",
		},
		corev1.ResourceList{"nvidia.com/gpu": resource.MustParse("8")},
	)
	spec := aimv1alpha2.AIMProfileSpecCommon{
		AcceleratorVendor: aimv1alpha1.AcceleratorVendorNVIDIA,
		AcceleratorType:   aimv1alpha1.AcceleratorTypeGPU,
		AcceleratorModel:  "H100",
		AcceleratorCount:  1,
	}
	result := MatchProfileNodes(NodesOnly([]corev1.Node{node}), spec, ResolveProfileResources(spec))
	if result.MatchingNodes != 0 || len(result.NodeMismatches) != 1 {
		t.Fatalf("result = %+v, want the mixed NVIDIA node excluded", result)
	}
	reason := result.NodeMismatches[0].Reasons[0]
	if !strings.Contains(reason, "more than one GPU model") || strings.Contains(reason, "DRA") {
		t.Fatalf("reason = %q, want the mixed-model reason without DRA advice", reason)
	}
}

func TestResolveResources_generatedValuesRespectExplicitOppositeSide(t *testing.T) {
	tests := []struct {
		name      string
		accelType aimv1alpha1.AcceleratorType
		count     int32
		resources *corev1.ResourceRequirements
		resource  corev1.ResourceName
		wantReq   string
		wantLimit string
	}{
		{
			name:      "explicit GPU request is mirrored into generated limit",
			accelType: aimv1alpha1.AcceleratorTypeGPU,
			count:     4,
			resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceName("amd.com/gpu"): resource.MustParse("2")},
			},
			resource:  corev1.ResourceName("amd.com/gpu"),
			wantReq:   "2",
			wantLimit: "2",
		},
		{
			name:      "explicit CPU limit caps generated CPU request",
			accelType: aimv1alpha1.AcceleratorTypeGPU,
			count:     1,
			resources: &corev1.ResourceRequirements{
				Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2")},
			},
			resource:  corev1.ResourceCPU,
			wantReq:   "2",
			wantLimit: "2",
		},
		{
			name:      "explicit memory request raises generated memory limit",
			accelType: aimv1alpha1.AcceleratorTypeGPU,
			count:     1,
			resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Gi")},
			},
			resource:  corev1.ResourceMemory,
			wantReq:   "64Gi",
			wantLimit: "64Gi",
		},
		{
			name:      "explicit memory limit caps generated memory request",
			accelType: aimv1alpha1.AcceleratorTypeGPU,
			count:     1,
			resources: &corev1.ResourceRequirements{
				Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("16Gi")},
			},
			resource:  corev1.ResourceMemory,
			wantReq:   "16Gi",
			wantLimit: "16Gi",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveResources(tt.accelType, tt.count, tt.resources, "", nil)
			if got == nil {
				t.Fatal("ResolveResources returned nil")
			}
			if request := got.Requests[tt.resource]; request.String() != tt.wantReq {
				t.Errorf("request = %s, want %s", request.String(), tt.wantReq)
			}
			if limit := got.Limits[tt.resource]; limit.String() != tt.wantLimit {
				t.Errorf("limit = %s, want %s", limit.String(), tt.wantLimit)
			}
		})
	}
}

func TestResolveResourcesForPartition_scalesGPUHostDefaults(t *testing.T) {
	tests := []struct {
		name       string
		count      int32
		mode       string
		wantCPU    string
		wantMemory string
		wantLimit  string
	}{
		{
			name:       "eight CPX slices equal one whole GPU of host defaults",
			count:      8,
			mode:       "CPX-NPS4",
			wantCPU:    "4",
			wantMemory: "32Gi",
			wantLimit:  "48Gi",
		},
		{
			name:       "one CPX slice receives one eighth of host defaults",
			count:      1,
			mode:       "CPX-NPS4",
			wantCPU:    "500m",
			wantMemory: "4Gi",
			wantLimit:  "6Gi",
		},
		{
			name:  "generic partitioned mode omits geometry-dependent host defaults",
			count: 1,
			mode:  "partitioned",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveResourcesForPartition(
				aimv1alpha1.AcceleratorTypeGPU,
				tt.count,
				nil,
				"MI300X",
				nil,
				tt.mode,
			)
			if got == nil {
				t.Fatal("ResolveResourcesForPartition returned nil")
			}
			if tt.wantCPU == "" {
				if qty, exists := got.Requests[corev1.ResourceCPU]; exists {
					t.Errorf("unexpected CPU default: %s", qty.String())
				}
				if qty, exists := got.Requests[corev1.ResourceMemory]; exists {
					t.Errorf("unexpected memory request default: %s", qty.String())
				}
				if qty, exists := got.Limits[corev1.ResourceMemory]; exists {
					t.Errorf("unexpected memory limit default: %s", qty.String())
				}
				return
			}
			if cpu := got.Requests[corev1.ResourceCPU]; cpu.String() != tt.wantCPU {
				t.Errorf("cpu = %s, want %s", cpu.String(), tt.wantCPU)
			}
			if memory := got.Requests[corev1.ResourceMemory]; memory.String() != tt.wantMemory {
				t.Errorf("memory request = %s, want %s", memory.String(), tt.wantMemory)
			}
			if limit := got.Limits[corev1.ResourceMemory]; limit.String() != tt.wantLimit {
				t.Errorf("memory limit = %s, want %s", limit.String(), tt.wantLimit)
			}
		})
	}
}

func TestResolveProfileResources_minHostMemory(t *testing.T) {
	gpu := func(count int32) aimv1alpha2.AIMProfileSpecCommon {
		return aimv1alpha2.AIMProfileSpecCommon{
			AcceleratorType:  aimv1alpha1.AcceleratorTypeGPU,
			AcceleratorModel: "MI300X",
			AcceleratorCount: count,
		}
	}
	epyc := func() aimv1alpha2.AIMProfileSpecCommon {
		return aimv1alpha2.AIMProfileSpecCommon{
			AcceleratorType:  aimv1alpha1.AcceleratorTypeCPU,
			AcceleratorModel: "EPYC_ZEN5",
			AcceleratorCount: 64,
			EngineEnv:        map[string]string{"VLLM_CPU_KVCACHE_SPACE": "40"},
		}
	}
	omni := gpu(1)
	omni.Engine = "vllm_omni"
	tests := []struct {
		name      string
		spec      aimv1alpha2.AIMProfileSpecCommon
		floor     string
		resources *corev1.ResourceRequirements
		wantReq   string
		wantLimit string
	}{
		{
			name:      "floor above the GPU defaults raises the request, and the limit by /dev/shm more",
			spec:      gpu(1),
			floor:     "256Gi",
			wantReq:   "256Gi",
			wantLimit: "264Gi",
		},
		{
			name:      "vLLM-Omni limit adds its larger /dev/shm",
			spec:      omni,
			floor:     "256Gi",
			wantReq:   "256Gi",
			wantLimit: "288Gi",
		},
		{
			name:      "floor below the GPU defaults keeps them",
			spec:      gpu(4),
			floor:     "64Gi",
			wantReq:   "128Gi",
			wantLimit: "192Gi",
		},
		{
			name:  "explicit memory request wins over the floor",
			spec:  gpu(1),
			floor: "256Gi",
			resources: &corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("16Gi")},
			},
			wantReq:   "16Gi",
			wantLimit: "264Gi",
		},
		{
			name:  "explicit memory limit caps the floor",
			spec:  gpu(1),
			floor: "256Gi",
			resources: &corev1.ResourceRequirements{
				Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Gi")},
			},
			wantReq:   "128Gi",
			wantLimit: "128Gi",
		},
		{
			name:      "EPYC keeps Guaranteed QoS at the floor plus /dev/shm",
			spec:      epyc(),
			floor:     "512Gi",
			wantReq:   "520Gi",
			wantLimit: "520Gi",
		},
		{
			name:  "EPYC explicit memory limit below the floor becomes the request",
			spec:  epyc(),
			floor: "512Gi",
			resources: &corev1.ResourceRequirements{
				Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Gi")},
			},
			wantReq:   "64Gi",
			wantLimit: "64Gi",
		},
		{
			name:  "EPYC explicit memory limit above the generated value becomes the request",
			spec:  epyc(),
			floor: "0",
			resources: &corev1.ResourceRequirements{
				Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("200Gi")},
			},
			wantReq:   "200Gi",
			wantLimit: "200Gi",
		},
		{
			name: "geometry-agnostic partitioning requests only the floor",
			spec: aimv1alpha2.AIMProfileSpecCommon{
				AcceleratorType:             aimv1alpha1.AcceleratorTypeGPU,
				AcceleratorModel:            "MI300X",
				AcceleratorCount:            1,
				AcceleratorPartitioningMode: PartitioningModePartitioned,
			},
			floor:   "64Gi",
			wantReq: "64Gi",
		},
		{
			name:    "profile without an accelerator requests the floor",
			spec:    aimv1alpha2.AIMProfileSpecCommon{},
			floor:   "8Gi",
			wantReq: "8Gi",
		},
		{
			name:      "zero floor is ignored",
			spec:      gpu(1),
			floor:     "0",
			wantReq:   "32Gi",
			wantLimit: "48Gi",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec := tt.spec
			floor := resource.MustParse(tt.floor)
			spec.MinHostMemory = &floor
			spec.Resources = tt.resources
			got := ResolveProfileResources(spec)
			if got == nil {
				t.Fatal("ResolveProfileResources returned nil")
			}
			if request := got.Requests[corev1.ResourceMemory]; request.String() != tt.wantReq {
				t.Errorf("memory request = %s, want %s", request.String(), tt.wantReq)
			}
			limit, hasLimit := got.Limits[corev1.ResourceMemory]
			switch {
			case tt.wantLimit == "" && hasLimit:
				t.Errorf("unexpected memory limit %s", limit.String())
			case tt.wantLimit != "" && limit.String() != tt.wantLimit:
				t.Errorf("memory limit = %s, want %s", limit.String(), tt.wantLimit)
			}
		})
	}
}

func TestResolveProfileResources_explicitCPULimit(t *testing.T) {
	tests := []struct {
		name             string
		acceleratorModel string
		wantRequest      string
	}{
		{name: "EPYC takes the limit as the request for Guaranteed QoS", acceleratorModel: "EPYC_ZEN5", wantRequest: "96"},
		{name: "other CPU keeps the accelerator count", acceleratorModel: "XEON", wantRequest: "64"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ResolveProfileResources(aimv1alpha2.AIMProfileSpecCommon{
				AcceleratorType:  aimv1alpha1.AcceleratorTypeCPU,
				AcceleratorModel: tt.acceleratorModel,
				AcceleratorCount: 64,
				Resources: &corev1.ResourceRequirements{
					Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("96")},
				},
			})
			if request := got.Requests[corev1.ResourceCPU]; request.String() != tt.wantRequest {
				t.Errorf("cpu request = %s, want %s", request.String(), tt.wantRequest)
			}
			if limit := got.Limits[corev1.ResourceCPU]; limit.String() != "96" {
				t.Errorf("cpu limit = %s, want the explicit 96", limit.String())
			}
		})
	}
}

func TestDeriveEPYCMemoryGi(t *testing.T) {
	tests := []struct {
		name      string
		engineEnv map[string]string
		want      int64
	}{
		{"VLLM_CPU_KVCACHE_SPACE=80 doubles to 160", map[string]string{"VLLM_CPU_KVCACHE_SPACE": "80"}, 160},
		{"VLLM_CPU_KVCACHE_SPACE=40 doubles to 80", map[string]string{"VLLM_CPU_KVCACHE_SPACE": "40"}, 80},
		{"missing env var uses default", nil, defaultEPYCMemoryGi},
		{"empty map uses default", map[string]string{}, defaultEPYCMemoryGi},
		{"non-numeric value uses default", map[string]string{"VLLM_CPU_KVCACHE_SPACE": "invalid"}, defaultEPYCMemoryGi},
		{"zero value uses default", map[string]string{"VLLM_CPU_KVCACHE_SPACE": "0"}, defaultEPYCMemoryGi},
		{"negative value uses default", map[string]string{"VLLM_CPU_KVCACHE_SPACE": "-10"}, defaultEPYCMemoryGi},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := deriveEPYCMemoryGi(tt.engineEnv)
			if got != tt.want {
				t.Errorf("deriveEPYCMemoryGi() = %d, want %d", got, tt.want)
			}
		})
	}
}
