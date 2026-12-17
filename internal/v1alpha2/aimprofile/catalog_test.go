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

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
)

// testAimIDCustomTransformer is reused by the custom-model base-profile
// catalog parse tests.
const testAimIDCustomTransformer = "acme/custom-transformer"

func TestParseDiscoveryCatalog_FromRawYAMLs(t *testing.T) {
	t.Parallel()

	profileYAML := `aim_id: meta-llama/Llama-3-8B-Instruct
model_id: meta-llama/Llama-3-8B-Instruct
metadata:
  engine: vllm_omni
  variant: usp1
  metric: latency
  precision: fp8
  type: standard
  primary: true
  capabilities:
    tool_calling: true
    structured_outputs: true
    reasoning: true
  future_runtime_hint:
    mode: fast
  accelerator_model: MI300X
  accelerator_count: 1
  features:
    - adapters
env_vars:
  VLLM_USE_TRITON_FLASH_ATTN: "1"
future_top_level:
  enabled: true
`

	configMap := &corev1.ConfigMap{
		Data: map[string]string{
			FlattenProfilePath("meta-llama/Llama-3-8B-Instruct/vllm_omni-mi300x-fp8-tp1-latency-usp1.yaml"): profileYAML,
			DiscoveryCacheMetadataKey: `{
  "aimId": "meta-llama/Llama-3-8B-Instruct",
  "sourceImage": "quay.io/amd/aim-llama:0.9.0",
  "baseImage": "quay.io/amd/aim-base:0.9.0",
  "sourceSpecHash": "abc123",
  "discoveryCommandVersion": "v1"
}`,
		},
	}

	parsed, err := ParseDiscoveryCatalog(configMap)
	if err != nil {
		t.Fatalf("ParseDiscoveryCatalog() error = %v", err)
	}
	if parsed.AimID != "meta-llama/Llama-3-8B-Instruct" {
		t.Fatalf("parsed.AimID = %q, want metadata aimId", parsed.AimID)
	}
	if parsed.BaseImage != "quay.io/amd/aim-base:0.9.0" {
		t.Fatalf("parsed.BaseImage = %q, want metadata baseImage", parsed.BaseImage)
	}
	if len(parsed.Profiles) != 1 {
		t.Fatalf("len(parsed.Profiles) = %d, want 1", len(parsed.Profiles))
	}
	item := parsed.Profiles[0]
	if item.Spec.ProfileId != "vllm_omni-mi300x-fp8-tp1-latency-usp1" {
		t.Fatalf("ProfileId = %q, want discovered vllm_omni filename stem", item.Spec.ProfileId)
	}
	if item.Spec.Engine != "vllm_omni" {
		t.Fatalf("Engine = %q, want vllm_omni", item.Spec.Engine)
	}
	if item.Spec.Variant != "usp1" {
		t.Fatalf("Variant = %q, want usp1", item.Spec.Variant)
	}
	if item.Spec.Image != "quay.io/amd/aim-llama:0.9.0" {
		t.Fatalf("Image = %q, want metadata sourceImage", item.Spec.Image)
	}
	if item.Spec.AcceleratorModel != "MI300X" {
		t.Fatalf("AcceleratorModel = %q, want MI300X", item.Spec.AcceleratorModel)
	}
	if item.Spec.AcceleratorCount != 1 {
		t.Fatalf("AcceleratorCount = %d, want 1", item.Spec.AcceleratorCount)
	}
	// The image's metadata.features must be materialised onto the profile spec
	// so the AIMService gate and the re-emitted runtime profile both honour
	// the adapter capability the image originally declared.
	if len(item.Spec.Features) != 1 || item.Spec.Features[0] != "adapters" {
		t.Fatalf("Features = %v, want [adapters]", item.Spec.Features)
	}
	if !item.Spec.Primary {
		t.Fatal("Primary = false, want true")
	}
	if !item.PrimaryExplicit {
		t.Fatal("PrimaryExplicit = false, want true (YAML stamps `primary: true`)")
	}

	candidates := parsed.ToCandidates()
	if len(candidates) != 1 {
		t.Fatalf("len(candidates) = %d, want 1", len(candidates))
	}
	if candidates[0].BaseImage != "quay.io/amd/aim-base:0.9.0" {
		t.Fatalf("candidate BaseImage = %q, want metadata baseImage", candidates[0].BaseImage)
	}
	contract := candidates[0].YAMLContract
	for _, field := range []string{"accelerator_model", "accelerator_count", "primary", "features"} {
		if !contract.HasMetadataField(field) {
			t.Errorf("candidate YAML contract missing %q: %s", field, contract.Encode())
		}
	}
	extensions := contract.Extensions()
	if _, ok := extensions.Metadata["capabilities"]; !ok {
		t.Errorf("candidate YAML contract dropped capabilities: %#v", extensions.Metadata)
	}
	if _, ok := extensions.Metadata["future_runtime_hint"]; !ok {
		t.Errorf("candidate YAML contract dropped future_runtime_hint: %#v", extensions.Metadata)
	}
	if _, ok := extensions.TopLevel["future_top_level"]; !ok {
		t.Errorf("candidate YAML contract dropped future_top_level: %#v", extensions.TopLevel)
	}
}

func TestParseProfileYAMLIntoCatalogItem_InfersYAMLContract(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		metadata string
		present  []string
		absent   []string
	}{
		{
			name: "legacy GPU fields",
			metadata: `
  gpu: MI300X
  gpu_count: 1
  manual_selection_only: false`,
			present: []string{"gpu", "gpu_count", "manual_selection_only"},
			absent:  []string{"accelerator_model", "accelerator_type", "accelerator_count"},
		},
		{
			name: "transitional accelerator fields",
			metadata: `
  accelerator_type: gpu
  accelerator_model: MI300X
  accelerator_count: 1
  manual_selection_only: false`,
			present: []string{"accelerator_model", "accelerator_type", "accelerator_count", "manual_selection_only"},
			absent:  []string{"gpu", "gpu_count"},
		},
		{
			name: "strict accelerator fields",
			metadata: `
  accelerator_type: gpu
  accelerator_model: MI300X
  accelerator_count: 1`,
			present: []string{"accelerator_model", "accelerator_type", "accelerator_count"},
			absent:  []string{"gpu", "gpu_count", "manual_selection_only"},
		},
		{
			name: "mixed source fields",
			metadata: `
  gpu: MI300X
  gpu_count: 1
  accelerator_type: gpu
  accelerator_model: MI300X
  accelerator_count: 1
  manual_selection_only: false`,
			present: []string{
				"gpu", "gpu_count",
				"accelerator_model", "accelerator_type", "accelerator_count",
				"manual_selection_only",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`aim_id: org/model
model_id: org/model
metadata:
  engine: vllm
  metric: latency
  precision: fp16
  type: optimized` + tc.metadata + `
engine_args: {}
env_vars: {}
`)
			item, err := parseProfileYAMLIntoCatalogItem(
				raw,
				"org/model/vllm-mi300x-fp16-tp1-latency.yaml",
				"org/model",
				"registry.example/aim-model:test",
				"registry.example/aim-base:test",
				"test",
			)
			if err != nil {
				t.Fatalf("parseProfileYAMLIntoCatalogItem: %v", err)
			}
			for _, field := range tc.present {
				if !item.YAMLContract.HasMetadataField(field) {
					t.Errorf("YAMLContract missing %q: %s", field, item.YAMLContract.Encode())
				}
			}
			for _, field := range tc.absent {
				if item.YAMLContract.HasMetadataField(field) {
					t.Errorf("YAMLContract unexpectedly contains %q: %s", field, item.YAMLContract.Encode())
				}
			}
		})
	}
}

func TestParseProfileYAMLIntoCatalogItem_DeclaredDownloadFilter(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		modelID     string
		declaration string
		wantSources []aimv1alpha1.AIMModelSource
	}{
		{
			name:        "absent declaration keeps the default source",
			modelID:     "org/model",
			wantSources: []aimv1alpha1.AIMModelSource{{ModelID: "org/model", SourceURI: "hf://org/model"}},
		},
		{
			name:        "null declaration is no declaration",
			modelID:     "org/model",
			declaration: "download_filter: null\n",
			wantSources: []aimv1alpha1.AIMModelSource{{ModelID: "org/model", SourceURI: "hf://org/model"}},
		},
		{
			name:        "empty object requests the complete repository",
			modelID:     "org/model",
			declaration: "download_filter: {}\n",
			wantSources: []aimv1alpha1.AIMModelSource{{
				ModelID: "org/model", SourceURI: "hf://org/model", DownloadFilter: &aimv1alpha1.AIMDownloadFilter{},
			}},
		},
		{
			name:    "include and exclude globs are carried",
			modelID: "org/model",
			declaration: `download_filter:
  include: ["*.safetensors", "transformer/*"]
  exclude: ["*.bin"]
`,
			wantSources: []aimv1alpha1.AIMModelSource{{
				ModelID:   "org/model",
				SourceURI: "hf://org/model",
				DownloadFilter: &aimv1alpha1.AIMDownloadFilter{
					Include: []string{"*.safetensors", "transformer/*"},
					Exclude: []string{"*.bin"},
				},
			}},
		},
		{
			name:        "a declaration without model_id has no source to attach to",
			declaration: "download_filter: {}\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := "aim_id: org/model\n"
			if tc.modelID != "" {
				raw += "model_id: " + tc.modelID + "\n"
			}
			raw += `metadata:
  engine: vllm
  metric: latency
  precision: fp16
  type: optimized
engine_args: {}
env_vars: {}
` + tc.declaration
			item, err := parseProfileYAMLIntoCatalogItem(
				[]byte(raw),
				"org/model/vllm-mi300x-fp16-tp1-latency.yaml",
				"org/model",
				"registry.example/aim-model:test",
				"registry.example/aim-base:test",
				"test",
			)
			if err != nil {
				t.Fatalf("parseProfileYAMLIntoCatalogItem: %v", err)
			}
			if !reflect.DeepEqual(item.Spec.ModelSources, tc.wantSources) {
				t.Errorf("ModelSources = %#v, want %#v", item.Spec.ModelSources, tc.wantSources)
			}
			if _, ok := item.YAMLContract.Extensions().TopLevel["download_filter"]; ok {
				t.Errorf("download_filter must not be projected to the runtime profile: %s", item.YAMLContract.Encode())
			}
		})
	}
}

func TestParseProfileYAMLIntoCatalogItem_MinHostMemory(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		declaration string
		want        string
		wantErr     bool
	}{
		{name: "absent leaves the floor unset"},
		{name: "GiB value becomes a quantity", declaration: "  min_host_memory_gi: 256\n", want: "256Gi"},
		{name: "numeric string is accepted", declaration: "  min_host_memory_gi: \"256\"\n", want: "256Gi"},
		{name: "whole-number float is accepted", declaration: "  min_host_memory_gi: 256.0\n", want: "256Gi"},
		{name: "zero fails the parse", declaration: "  min_host_memory_gi: 0\n", wantErr: true},
		{name: "fractional value fails the parse", declaration: "  min_host_memory_gi: 1.5\n", wantErr: true},
		{name: "non-numeric value fails the parse", declaration: "  min_host_memory_gi: lots\n", wantErr: true},
		{name: "list value fails the parse", declaration: "  min_host_memory_gi: [256]\n", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := []byte(`aim_id: org/model
model_id: org/model
metadata:
  engine: vllm
  metric: latency
  precision: fp16
  type: optimized
` + tc.declaration + `engine_args: {}
env_vars: {}
`)
			item, err := parseProfileYAMLIntoCatalogItem(
				raw,
				"org/model/vllm-mi300x-fp16-tp1-latency.yaml",
				"org/model",
				"registry.example/aim-model:test",
				"registry.example/aim-base:test",
				"test",
			)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "min_host_memory_gi") {
					t.Fatalf("parseProfileYAMLIntoCatalogItem error = %v, want one naming min_host_memory_gi", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseProfileYAMLIntoCatalogItem: %v", err)
			}
			got := ""
			if item.Spec.MinHostMemory != nil {
				got = item.Spec.MinHostMemory.String()
			}
			if got != tc.want {
				t.Errorf("MinHostMemory = %q, want %q", got, tc.want)
			}
			_, opaque := item.YAMLContract.Extensions().Metadata["min_host_memory_gi"]
			if declared := tc.declaration != ""; opaque != declared {
				t.Errorf("min_host_memory_gi opaque extension = %v, want %v: %s", opaque, declared, item.YAMLContract.Encode())
			}
		})
	}
}

// TestParseDiscoveryCatalog_BoundProfilesWinOverGeneral pins the precedence
// rule that resolves the v1alpha2-profile-via-model-cpu-live oscillation:
// when an image leaks `general/<x>.yaml` from a base layer alongside a
// model-specific `$AIM_ID/<x>.yaml`, both YAMLs would otherwise produce
// catalog items with the same Name (basename-derived ProfileId), causing
// the AIMModel reconciler to oscillate the resulting AIMProfile spec.
// We expect the model-specific item to win and the leaked general/ item
// to be dropped.
func TestParseDiscoveryCatalog_BoundProfilesWinOverGeneral(t *testing.T) {
	t.Parallel()

	boundYAML := `aim_id: Qwen/Qwen3-0.6B
model_id: Qwen/Qwen3-0.6B
metadata:
  engine: vllm
  metric: latency
  precision: bf16
  type: unoptimized
  auto_selection_policy: any
  primary: true
  manual_selection_only: true
  accelerator_model: CPU
  accelerator_count: 1
env_vars: {}
`

	generalYAML := `metadata:
  engine: vllm
  metric: latency
  precision: bf16
  type: general
  primary: false
  manual_selection_only: false
  accelerator_model: CPU
  accelerator_count: 1
env_vars: {}
`

	configMap := &corev1.ConfigMap{
		Data: map[string]string{
			FlattenProfilePath("Qwen/Qwen3-0.6B/vllm-cpu-bf16-tp1-latency.yaml"): boundYAML,
			FlattenProfilePath("general/vllm-cpu-bf16-tp1-latency.yaml"):         generalYAML,
			DiscoveryCacheMetadataKey: `{
  "aimId": "Qwen/Qwen3-0.6B",
  "sourceImage": "ghcr.io/amdenterpriseai/aim-cpu-qwen-qwen3-0-6b:0.12.0-rc16",
  "discoveryCommandVersion": "v1"
}`,
		},
	}

	parsed, err := ParseDiscoveryCatalog(configMap)
	if err != nil {
		t.Fatalf("ParseDiscoveryCatalog() error = %v", err)
	}
	if len(parsed.Profiles) != 1 {
		t.Fatalf("len(parsed.Profiles) = %d, want 1 (general/ leakage should be dropped); got %#v",
			len(parsed.Profiles), parsed.Profiles)
	}
	got := parsed.Profiles[0]
	if got.RelPath != "Qwen/Qwen3-0.6B/vllm-cpu-bf16-tp1-latency.yaml" {
		t.Fatalf("RelPath = %q, want the bound (Qwen/Qwen3-0.6B/...) item", got.RelPath)
	}
	if !got.Spec.Primary {
		t.Fatal("Primary = false, want bound spec (Primary=true)")
	}
	if got.Spec.AutoSelectionPolicy != aimv1alpha1.AIMProfileAutoSelectionPolicyAny {
		t.Fatalf("AutoSelectionPolicy = %q, want any", got.Spec.AutoSelectionPolicy)
	}
	if got.Spec.ModelId != "Qwen/Qwen3-0.6B" {
		t.Fatalf("ModelId = %q, want Qwen/Qwen3-0.6B (bound item)", got.Spec.ModelId)
	}
	if len(got.Spec.ModelSources) == 0 {
		t.Fatal("ModelSources = empty, want non-empty (bound item must carry modelSources)")
	}
}

// TestParseDiscoveryCatalog_GeneralKeptForBaseImages pins the inverse case:
// an image without a bound AimID (a true base image, e.g. aim-base:X.Y) only
// emits general/ profiles. We must keep them — otherwise the v1alpha2 overlay
// path (AIMService profileOverrides supplying modelSources) has no source
// profile to materialise from.
func TestParseDiscoveryCatalog_GeneralKeptForBaseImages(t *testing.T) {
	t.Parallel()

	generalYAML := `metadata:
  engine: vllm
  metric: latency
  precision: bf16
  type: general
  accelerator_model: CPU
  accelerator_count: 1
env_vars: {}
`

	configMap := &corev1.ConfigMap{
		Data: map[string]string{
			FlattenProfilePath("general/vllm-cpu-bf16-tp1-latency.yaml"): generalYAML,
			DiscoveryCacheMetadataKey: `{
  "sourceImage": "quay.io/amd/aim-cpu-base:0.12.0",
  "discoveryCommandVersion": "v1"
}`,
		},
	}

	parsed, err := ParseDiscoveryCatalog(configMap)
	if err != nil {
		t.Fatalf("ParseDiscoveryCatalog() error = %v", err)
	}
	if len(parsed.Profiles) != 1 {
		t.Fatalf("len(parsed.Profiles) = %d, want 1 (general/ kept for unbound base images)", len(parsed.Profiles))
	}
	if parsed.Profiles[0].RelPath != "general/vllm-cpu-bf16-tp1-latency.yaml" {
		t.Fatalf("RelPath = %q, want the general/ item kept for base image",
			parsed.Profiles[0].RelPath)
	}
}

// TestParseDiscoveryCatalog_GeneralKeptWhenBoundEmpty pins graceful degradation:
// an image declares an AimID in its metadata but ships no $AIM_ID/ directory
// (mis-built or not yet bound to a model). We must keep general/ items so the
// user can still use the image via overrides; otherwise the catalog would be
// empty and the AIMModel would never publish a Ready managed profile.
func TestParseDiscoveryCatalog_GeneralKeptWhenBoundEmpty(t *testing.T) {
	t.Parallel()

	generalYAML := `metadata:
  engine: vllm
  metric: latency
  precision: bf16
  type: general
  accelerator_model: CPU
  accelerator_count: 1
env_vars: {}
`

	configMap := &corev1.ConfigMap{
		Data: map[string]string{
			FlattenProfilePath("general/vllm-cpu-bf16-tp1-latency.yaml"): generalYAML,
			DiscoveryCacheMetadataKey: `{
  "aimId": "Qwen/Qwen3-0.6B",
  "sourceImage": "ghcr.io/amdenterpriseai/aim-cpu-qwen-qwen3-0-6b:0.12.0-rc16",
  "discoveryCommandVersion": "v1"
}`,
		},
	}

	parsed, err := ParseDiscoveryCatalog(configMap)
	if err != nil {
		t.Fatalf("ParseDiscoveryCatalog() error = %v", err)
	}
	if len(parsed.Profiles) != 1 {
		t.Fatalf("len(parsed.Profiles) = %d, want 1 (general kept when bound is empty)", len(parsed.Profiles))
	}
}

// TestParseDiscoveryCatalog_BaseImageGeneralYamlsAreBaseProfiles covers the
// base-image (custom-model source) producer path: a base image whose
// general/*.yaml YAMLs omit aim_id, model_id, and model_sources should
// produce catalog items with empty identity that classify as
// !IsProfileDeployable (so the AIMModel materialiser stamps them with
// role=base).
func TestParseDiscoveryCatalog_BaseImageGeneralYamlsAreBaseProfiles(t *testing.T) {
	t.Parallel()

	// No aim_id, no model_id, no env_vars beyond the bare metadata block.
	generalYAML := `metadata:
  engine: vllm
  metric: latency
  precision: bf16
  type: general
  accelerator_model: MI300X
  accelerator_count: 1
`

	configMap := &corev1.ConfigMap{
		Data: map[string]string{
			FlattenProfilePath("general/vllm-mi300x-bf16-tp1-latency.yaml"): generalYAML,
			DiscoveryCacheMetadataKey: `{
  "sourceImage": "ghcr.io/amdenterpriseai/aim-base-vllm:0.1.0",
  "discoveryCommandVersion": "v1"
}`,
		},
	}

	parsed, err := ParseDiscoveryCatalog(configMap)
	if err != nil {
		t.Fatalf("ParseDiscoveryCatalog() error = %v", err)
	}
	if parsed.AimID != "" {
		t.Fatalf("catalog.AimID = %q, want empty for base-image discovery", parsed.AimID)
	}
	if len(parsed.Profiles) != 1 {
		t.Fatalf("len(parsed.Profiles) = %d, want 1", len(parsed.Profiles))
	}
	item := parsed.Profiles[0]
	if item.Spec.AimId != "" {
		t.Fatalf("item.Spec.AimId = %q, want empty for base-image base profile", item.Spec.AimId)
	}
	if item.Spec.ModelId != "" {
		t.Fatalf("item.Spec.ModelId = %q, want empty for base-image base profile", item.Spec.ModelId)
	}
	if len(item.Spec.ModelSources) != 0 {
		t.Fatalf("item.Spec.ModelSources = %#v, want nil/empty for base-image base profile", item.Spec.ModelSources)
	}
	if IsProfileDeployable(item.Spec) {
		t.Fatal("IsProfileDeployable(item.Spec) = true, want false for base-image base profile")
	}
	if got := ProfileRoleLabelValue(item.Spec); got != "base" {
		t.Fatalf("ProfileRoleLabelValue() = %q, want \"base\" for base-image base profile", got)
	}
}

// TestParseDiscoveryCatalog_AimIdOnlyYamlIsBaseProfile pins the mid-state:
// a base image's general/*.yaml may set aim_id alone (carrying the
// architecture identifier) but still omit model_sources. By
// IsProfileDeployable's definition that is still a base profile, and the
// AIMModel materialiser stamps it as role=base.
func TestParseDiscoveryCatalog_AimIdOnlyYamlIsBaseProfile(t *testing.T) {
	t.Parallel()

	yaml := `aim_id: ` + testAimIDCustomTransformer + `
metadata:
  engine: vllm
  metric: latency
  precision: bf16
  type: general
  accelerator_model: MI300X
  accelerator_count: 1
`

	configMap := &corev1.ConfigMap{
		Data: map[string]string{
			FlattenProfilePath("general/vllm-mi300x-bf16-tp1-latency.yaml"): yaml,
			DiscoveryCacheMetadataKey: `{
  "sourceImage": "ghcr.io/amdenterpriseai/aim-base-vllm:0.1.0",
  "discoveryCommandVersion": "v1"
}`,
		},
	}

	parsed, err := ParseDiscoveryCatalog(configMap)
	if err != nil {
		t.Fatalf("ParseDiscoveryCatalog() error = %v", err)
	}
	if len(parsed.Profiles) != 1 {
		t.Fatalf("len(parsed.Profiles) = %d, want 1", len(parsed.Profiles))
	}
	item := parsed.Profiles[0]
	if item.Spec.AimId != testAimIDCustomTransformer {
		t.Fatalf("item.Spec.AimId = %q, want per-YAML aim_id to be preserved", item.Spec.AimId)
	}
	if len(item.Spec.ModelSources) != 0 {
		t.Fatalf("item.Spec.ModelSources = %#v, want empty (no model_id in YAML)", item.Spec.ModelSources)
	}
	if IsProfileDeployable(item.Spec) {
		t.Fatal("IsProfileDeployable = true; spec with aimId alone but no modelSources must remain a base profile")
	}
}

func TestParseDiscoveryCatalog_PrimaryUnsetMarksItemImplicit(t *testing.T) {
	t.Parallel()

	// Legacy image: profile YAML omits `primary`, so the catalog item must
	// carry PrimaryExplicit=false and Spec.Primary=false. The downstream
	// AIMModel reconciler is responsible for backfilling Primary from the
	// OCI `recommendedDeployments` label.
	profileYAML := `aim_id: Qwen/Qwen3-32B
model_id: Qwen/Qwen3-32B
metadata:
  engine: vllm
  metric: latency
  precision: fp16
  type: optimized
  accelerator_model: MI300X
  accelerator_count: 1
`

	cm := &corev1.ConfigMap{
		Data: map[string]string{
			FlattenProfilePath("Qwen/Qwen3-32B/vllm-mi300x-fp16-tp1-latency.yaml"): profileYAML,
			DiscoveryCacheMetadataKey: `{"aimId":"Qwen/Qwen3-32B","sourceImage":"amdenterpriseai/aim-qwen:0.8.5"}`,
		},
	}
	parsed, err := ParseDiscoveryCatalog(cm)
	if err != nil {
		t.Fatalf("ParseDiscoveryCatalog() error = %v", err)
	}
	if len(parsed.Profiles) != 1 {
		t.Fatalf("len(Profiles) = %d, want 1", len(parsed.Profiles))
	}
	item := parsed.Profiles[0]
	if item.PrimaryExplicit {
		t.Error("PrimaryExplicit = true, want false (YAML did not stamp `primary`)")
	}
	if item.Spec.Primary {
		t.Error("Spec.Primary = true, want false (YAML did not stamp `primary`)")
	}
}

func TestParseDiscoveryCatalog_EmptyConfigMapHasNoDefinitions(t *testing.T) {
	t.Parallel()

	cm := &corev1.ConfigMap{Data: map[string]string{}}
	catalog, err := ParseDiscoveryCatalog(cm)
	if err != nil || len(catalog.Profiles) != 0 {
		t.Fatalf("readable empty catalog must permit pruning removed entries: %+v, %v", catalog, err)
	}
}

func TestFlattenProfilePath_RoundTrip(t *testing.T) {
	t.Parallel()

	cases := []struct {
		rel string
		key string
	}{
		{"foo.yaml", "profiles.foo.yaml"},
		{"foo/bar.yaml", "profiles.foo__bar.yaml"},
		{"a/b/c.yaml", "profiles.a__b__c.yaml"},
	}
	for _, tc := range cases {
		got := FlattenProfilePath(tc.rel)
		if got != tc.key {
			t.Errorf("FlattenProfilePath(%q) = %q, want %q", tc.rel, got, tc.key)
		}
		back, ok := UnflattenProfileKey(got)
		if !ok {
			t.Errorf("UnflattenProfileKey(%q) !ok", got)
			continue
		}
		if back != tc.rel {
			t.Errorf("UnflattenProfileKey(%q) = %q, want %q", got, back, tc.rel)
		}
	}

	if _, ok := UnflattenProfileKey("metadata.json"); ok {
		t.Error("UnflattenProfileKey(metadata.json) should return false")
	}
}
