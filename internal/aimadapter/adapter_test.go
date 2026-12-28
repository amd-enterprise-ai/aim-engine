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

package aimadapter

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	servingv1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/testutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimartifact"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimruntimeconfig"
)

const (
	testAdapterPVC       = "base-adapters-pvc"
	testAdapterPVCUID    = "base-adapters-pvc-uid"
	testOldAdapterPVC    = "old-pvc"
	testOldAdapterPVCUID = "old-uid"
	testNewAdapterPVC    = "new-pvc"
	testNewAdapterPVCUID = "new-uid"
)

func succeededJob(name string) *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Status: batchv1.JobStatus{
			Conditions: []batchv1.JobCondition{
				{Type: batchv1.JobComplete, Status: corev1.ConditionTrue},
			},
		},
	}
}

func failedJob(name, reason, message string) *batchv1.Job {
	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Status: batchv1.JobStatus{
			Conditions: []batchv1.JobCondition{
				{
					Type:    batchv1.JobFailed,
					Status:  corev1.ConditionTrue,
					Reason:  reason,
					Message: message,
				},
			},
		},
	}
}

// withSyncedSubtree marks the per-service subtree-sync Job as succeeded so
// Compose reports SubtreeReady (the ISVC mount gate).
func withSyncedSubtree(deps Dependencies, svc *aimv1alpha2.AIMService) Dependencies {
	deps.SubtreeSyncJob = controllerutils.FetchResult[*batchv1.Job]{
		Value: succeededJob(SubtreeSyncJobName(svc, deps.AdapterDiskPVC, deps.AdapterDiskPVCUID)),
	}
	return deps
}

// adapterArtifact builds a Ready adapter artifact bound to the given parent.
func adapterArtifact(name, parent string) *aimv1alpha1.AIMArtifact {
	return &aimv1alpha1.AIMArtifact{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: aimv1alpha1.AIMArtifactSpec{
			Type:           aimv1alpha1.ArtifactTypeAdapter,
			ParentArtifact: parent,
			ModelID:        "org/base",
			SourceURI:      "hf://org/" + name,
		},
		Status: aimv1alpha1.AIMArtifactStatus{
			Status:      constants.AIMStatusReady,
			AdapterPath: name,
		},
	}
}

// logicalAdapterArtifact builds a Ready adapter compatible by canonical model
// ID rather than by a concrete parent artifact name.
func logicalAdapterArtifact(compatibleWith ...string) *aimv1alpha1.AIMArtifact {
	const name = "lora-a"
	return &aimv1alpha1.AIMArtifact{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: aimv1alpha1.AIMArtifactSpec{
			Type:           aimv1alpha1.ArtifactTypeAdapter,
			CompatibleWith: compatibleWith,
			ModelID:        "org/" + name,
			SourceURI:      "hf://org/" + name,
		},
		Status: aimv1alpha1.AIMArtifactStatus{
			Status:      constants.AIMStatusReady,
			AdapterPath: name,
		},
	}
}

// modelParent builds a model artifact named "base" with the given adapter disk PVC.
func modelParent(pvc string) *aimv1alpha1.AIMArtifact {
	return &aimv1alpha1.AIMArtifact{
		ObjectMeta: metav1.ObjectMeta{Name: "base", Namespace: "default"},
		Spec:       aimv1alpha1.AIMArtifactSpec{Type: aimv1alpha1.ArtifactTypeModel, ModelID: "org/base"},
		Status:     aimv1alpha1.AIMArtifactStatus{AdapterPersistentVolumeClaim: pvc},
	}
}

// isvcWithContainer builds a minimal InferenceService with a predictor model
// container so AddVolumeMount has somewhere to attach the adapter disk.
func isvcWithContainer() *servingv1beta1.InferenceService {
	return &servingv1beta1.InferenceService{
		Spec: servingv1beta1.InferenceServiceSpec{
			Predictor: servingv1beta1.PredictorSpec{
				Model: &servingv1beta1.ModelSpec{},
			},
		},
	}
}

func serviceWithAdapters(names ...string) *aimv1alpha2.AIMService {
	refs := make([]aimv1alpha1.AIMServiceAdapterReference, 0, len(names))
	for _, n := range names {
		refs = append(refs, aimv1alpha1.AIMServiceAdapterReference{Name: n, Kind: aimv1alpha1.AdapterKindAIMArtifact})
	}
	return &aimv1alpha2.AIMService{
		ObjectMeta: metav1.ObjectMeta{Name: "svc", Namespace: "default", UID: types.UID("svc-uid-1")},
		Spec:       aimv1alpha1.AIMServiceSpec{Adapters: refs},
	}
}

// dynamicService builds a dynamic-mode service with no adapters declared, which
// still mounts the adapter disk.
func dynamicService() *aimv1alpha2.AIMService {
	svc := serviceWithAdapters()
	svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
	return svc
}

// statusAdapter builds a prior Downloaded per-adapter status entry (as it would
// appear on service.Status.Adapters from a previous reconcile).
func statusAdapter(name string) aimv1alpha1.AIMServiceAdapterStatus {
	return aimv1alpha1.AIMServiceAdapterStatus{
		Name:        name,
		AdapterPath: name,
		ModelID:     "org/base",
		State:       aimv1alpha1.AdapterStateDownloaded,
	}
}

// depsWith assembles Dependencies with a resolved parent and the given adapter
// artifacts so Compose can run end to end.
func depsWith(parent *aimv1alpha1.AIMArtifact, artifacts map[string]*aimv1alpha1.AIMArtifact) Dependencies {
	deps := Dependencies{
		AdapterArtifacts:      map[string]controllerutils.FetchResult[*aimv1alpha1.AIMArtifact]{},
		AdapterRuntimeConfigs: map[string]controllerutils.FetchResult[*aimv1alpha1.AIMRuntimeConfigCommon]{},
		StagingJobs:           map[string]controllerutils.FetchResult[*batchv1.Job]{},
	}
	if parent != nil {
		pf := controllerutils.FetchResult[*aimv1alpha1.AIMArtifact]{Value: parent}
		deps.ParentArtifact = &pf
		deps.PublishedParentUID = parent.UID
		deps.AdapterDiskPVC = parent.Status.AdapterPersistentVolumeClaim
		if deps.AdapterDiskPVC != "" {
			deps.AdapterDiskPVCUID = testAdapterPVCUID
		}
	}
	for name, art := range artifacts {
		deps.AdapterArtifacts[name] = controllerutils.FetchResult[*aimv1alpha1.AIMArtifact]{Value: art}
	}
	return deps
}

func TestComposeHappyPath(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
	})

	st := Compose(svc, deps)

	if st.ConfigErr != nil {
		t.Fatalf("unexpected config error: %v", st.ConfigErr)
	}
	if st.AdapterDiskPVC != testAdapterPVC {
		t.Errorf("AdapterDiskPVC = %q, want %s", st.AdapterDiskPVC, testAdapterPVC)
	}
	if len(st.Adapters) != 1 || st.Adapters[0].State != aimv1alpha1.AdapterStatePending {
		t.Errorf("expected single pending adapter (no job yet), got %+v", st.Adapters)
	}
	if st.MaxRank != constants.DefaultAIMAdapterRank {
		t.Errorf("MaxRank = %d, want omitted-rank default %d", st.MaxRank, constants.DefaultAIMAdapterRank)
	}
}

func TestComposeStaticInfersMaximumDeclaredRank(t *testing.T) {
	svc := serviceWithAdapters("lora-a", "lora-b")
	a := adapterArtifact("lora-a", "base")
	b := adapterArtifact("lora-b", "base")
	rank16 := int32(16)
	rank64 := int32(64)
	a.Spec.Rank = &rank16
	b.Spec.Rank = &rank64

	st := ComposeWithRuntimeConfig(
		svc,
		depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
			"lora-a": a,
			"lora-b": b,
		}),
		&aimv1alpha1.AIMRuntimeConfigCommon{
			AIMServiceRuntimeConfig: aimv1alpha1.AIMServiceRuntimeConfig{
				AdapterRuntime: &aimv1alpha1.AIMAdapterRuntimeConfig{MaxRank: ptr.To[int32](8)},
			},
		},
		nil,
	)

	if st.ConfigErr != nil {
		t.Fatalf("static rank inference returned config error: %v", st.ConfigErr)
	}
	if st.MaxRank != 64 {
		t.Errorf("MaxRank = %d, want largest declared rank 64", st.MaxRank)
	}
}

func TestComposeStaticPreservesLastResolvedRankDuringArtifactGap(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Status.AdapterMaxRank = 64
	deps := depsWith(modelParent(testAdapterPVC), nil)

	st := Compose(svc, deps)
	if st.ConfigErr != nil {
		t.Fatalf("transient missing artifact returned config error: %v", st.ConfigErr)
	}
	if st.MaxRank != 64 {
		t.Errorf("MaxRank = %d, want previously resolved 64", st.MaxRank)
	}

	status := svc.Status
	DecorateStatus(&status, nil, st)
	if status.AdapterMaxRank != svc.Status.AdapterMaxRank {
		t.Errorf("status.AdapterMaxRank = %d, want previously resolved %d", status.AdapterMaxRank, svc.Status.AdapterMaxRank)
	}
}

func TestComposeStaticRoundsRankToSupportedCeiling(t *testing.T) {
	for _, tc := range []struct {
		rank int32
		want int32
	}{
		{rank: 1, want: 1},
		{rank: 7, want: 8},
		{rank: 17, want: 32},
		{rank: 300, want: 320},
	} {
		t.Run(fmt.Sprintf("rank-%d", tc.rank), func(t *testing.T) {
			svc := serviceWithAdapters("lora-a")
			artifact := adapterArtifact("lora-a", "base")
			artifact.Spec.Rank = ptr.To(tc.rank)

			st := Compose(svc, depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
				"lora-a": artifact,
			}))

			if st.ConfigErr != nil {
				t.Fatalf("unexpected config error: %v", st.ConfigErr)
			}
			if st.MaxRank != tc.want {
				t.Errorf("MaxRank = %d, want supported ceiling %d", st.MaxRank, tc.want)
			}
		})
	}
}

func TestComposeStaticRejectsRankAboveRuntimeMaximum(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	artifact := adapterArtifact("lora-a", "base")
	artifact.Spec.Rank = ptr.To[int32](513)

	st := Compose(svc, depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": artifact,
	}))

	if st.ConfigErr == nil {
		t.Fatal("expected rank above 512 to be rejected")
	}
}

// Static ceilings must track the declared artifacts in both directions. Seeding
// the recomputation from status would make the value monotonic, so a 64 -> 16
// correction would never reach the workload.
func TestComposeStaticLowersRankWhenArtifactsShrink(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Status.AdapterMaxRank = 64
	artifact := adapterArtifact("lora-a", "base")
	artifact.Spec.Rank = ptr.To[int32](16)

	st := Compose(svc, depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": artifact,
	}))

	if st.ConfigErr != nil {
		t.Fatalf("unexpected config error: %v", st.ConfigErr)
	}
	if st.MaxRank != 16 {
		t.Errorf("MaxRank = %d, want recomputed 16 (must not ratchet at 64)", st.MaxRank)
	}
}

// status.adapterMaxRank reports the last valid resolved ceiling, so a rejected
// configuration must not overwrite it.
func TestDecorateStatusKeepsLastValidRankWhenConfigInvalid(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
	svc.Spec.AdapterRuntime = &aimv1alpha1.AIMAdapterRuntimeConfig{MaxRank: ptr.To[int32](8)}
	artifact := adapterArtifact("lora-a", "base")
	artifact.Spec.Rank = ptr.To[int32](64)

	st := Compose(svc, depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": artifact,
	}))
	if st.ConfigErr == nil {
		t.Fatal("expected the lowered ceiling to be rejected")
	}

	status := aimv1alpha1.AIMServiceStatus{AdapterMaxRank: 64}
	DecorateStatus(&status, nil, st)
	if status.AdapterMaxRank != 64 {
		t.Errorf("status.AdapterMaxRank = %d, want the last valid 64 (not the rejected 8)", status.AdapterMaxRank)
	}
}

func TestComposeDynamicMaxRankResolutionAndValidation(t *testing.T) {
	rank64 := int32(64)
	artifact := adapterArtifact("lora-a", "base")
	artifact.Spec.Rank = &rank64
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": artifact,
	})

	t.Run("default rejects adapter above 32", func(t *testing.T) {
		svc := serviceWithAdapters("lora-a")
		svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic

		st := ComposeWithRuntimeConfig(svc, deps, nil, nil)
		if st.ConfigErr == nil {
			t.Fatal("expected rank above the dynamic default to be rejected")
		}
		if st.MaxRank != constants.DefaultAIMAdapterMaxRank {
			t.Errorf("MaxRank = %d, want default %d", st.MaxRank, constants.DefaultAIMAdapterMaxRank)
		}
	})

	t.Run("runtime config raises ceiling", func(t *testing.T) {
		svc := serviceWithAdapters("lora-a")
		svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
		runtimeConfig := &aimv1alpha1.AIMRuntimeConfigCommon{
			AIMServiceRuntimeConfig: aimv1alpha1.AIMServiceRuntimeConfig{
				AdapterRuntime: &aimv1alpha1.AIMAdapterRuntimeConfig{MaxRank: ptr.To[int32](64)},
			},
		}

		st := ComposeWithRuntimeConfig(svc, deps, runtimeConfig, nil)
		if st.ConfigErr != nil {
			t.Fatalf("runtime-configured rank should be accepted: %v", st.ConfigErr)
		}
		if st.MaxRank != 64 {
			t.Errorf("MaxRank = %d, want runtime-configured 64", st.MaxRank)
		}
	})

	t.Run("service setting overrides runtime config", func(t *testing.T) {
		svc := serviceWithAdapters("lora-a")
		svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
		svc.Spec.AdapterRuntime = &aimv1alpha1.AIMAdapterRuntimeConfig{MaxRank: ptr.To[int32](64)}
		runtimeConfig := &aimv1alpha1.AIMRuntimeConfigCommon{
			AIMServiceRuntimeConfig: aimv1alpha1.AIMServiceRuntimeConfig{
				AdapterRuntime: &aimv1alpha1.AIMAdapterRuntimeConfig{MaxRank: ptr.To[int32](32)},
			},
		}

		st := ComposeWithRuntimeConfig(svc, deps, runtimeConfig, nil)
		if st.ConfigErr != nil {
			t.Fatalf("service-configured rank should win: %v", st.ConfigErr)
		}
		if st.MaxRank != 64 {
			t.Errorf("MaxRank = %d, want service-configured 64", st.MaxRank)
		}
	})
}

func TestComposeDynamicDefersRankResolutionWhenRuntimeConfigFetchFails(t *testing.T) {
	artifact := adapterArtifact("lora-a", "base")
	artifact.Spec.Rank = ptr.To[int32](64)
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": artifact,
	})
	fetchErr := fmt.Errorf("runtime config fetch failed")

	t.Run("preserves last resolved ceiling", func(t *testing.T) {
		svc := serviceWithAdapters("lora-a")
		svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
		svc.Status.AdapterMaxRank = 64

		st := ComposeWithRuntimeConfig(svc, deps, nil, fetchErr)
		if st.ConfigErr != nil {
			t.Fatalf("RuntimeConfig fetch failure must be reported by its component health, got adapter config error: %v", st.ConfigErr)
		}
		if st.MaxRank != 64 {
			t.Errorf("MaxRank = %d, want last resolved 64", st.MaxRank)
		}

		status := svc.Status
		DecorateStatus(&status, nil, st)
		if status.AdapterMaxRank != 64 {
			t.Errorf("status.AdapterMaxRank = %d, want preserved 64", status.AdapterMaxRank)
		}
	})

	t.Run("does not invent default or reject adapter before first resolution", func(t *testing.T) {
		svc := serviceWithAdapters("lora-a")
		svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic

		st := ComposeWithRuntimeConfig(svc, deps, nil, fetchErr)
		if st.ConfigErr != nil {
			t.Fatalf("unresolved RuntimeConfig must not produce a false rank validation error: %v", st.ConfigErr)
		}
		if st.MaxRank != 0 {
			t.Errorf("MaxRank = %d, want unresolved zero until RuntimeConfig fetch succeeds", st.MaxRank)
		}

		status := svc.Status
		DecorateStatus(&status, nil, st)
		if status.AdapterMaxRank != 0 {
			t.Errorf("status.AdapterMaxRank = %d, want status left unset", status.AdapterMaxRank)
		}
	})
}

func TestComposeDynamicDefersDecreaseUntilAllRanksResolve(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
	svc.Spec.AdapterRuntime = &aimv1alpha1.AIMAdapterRuntimeConfig{MaxRank: ptr.To[int32](32)}
	svc.Status.AdapterMaxRank = 64

	st := Compose(svc, depsWith(modelParent(testAdapterPVC), nil))
	if st.ConfigErr != nil {
		t.Fatalf("transient missing artifact returned config error: %v", st.ConfigErr)
	}
	if st.MaxRank != 64 {
		t.Errorf("MaxRank = %d during lookup gap, want applied 64", st.MaxRank)
	}

	artifact := adapterArtifact("lora-a", "base")
	artifact.Spec.Rank = ptr.To[int32](16)
	st = Compose(svc, depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": artifact,
	}))
	if st.ConfigErr != nil {
		t.Fatalf("resolved compatible adapter returned config error: %v", st.ConfigErr)
	}
	if st.MaxRank != 32 {
		t.Errorf("MaxRank = %d after rank resolution, want configured 32", st.MaxRank)
	}
}

func TestComposeParentMismatch(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	// Adapter points at a different parent than the resolved base model.
	deps := depsWith(modelParent("pvc"), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "other-base"),
	})

	st := Compose(svc, deps)
	if st.ConfigErr == nil {
		t.Error("expected ParentArtifactMismatch config error")
	}
}

func TestComposeLogicalCompatibility(t *testing.T) {
	tests := []struct {
		name           string
		compatibleWith []string
		wantErr        bool
	}{
		{
			name:           "matching model ID",
			compatibleWith: []string{"org/base"},
		},
		{
			name:           "any listed model ID may match",
			compatibleWith: []string{"org/other", "org/base"},
		},
		{
			name:           "incompatible model ID",
			compatibleWith: []string{"org/other"},
			wantErr:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceWithAdapters("lora-a")
			deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
				"lora-a": logicalAdapterArtifact(tt.compatibleWith...),
			})

			st := Compose(svc, deps)
			if (st.ConfigErr != nil) != tt.wantErr {
				t.Fatalf("ConfigErr = %v, wantErr %v", st.ConfigErr, tt.wantErr)
			}
			if !tt.wantErr && st.Adapters[0].BaseModelID != "org/base" {
				t.Errorf("BaseModelID = %q, want org/base", st.Adapters[0].BaseModelID)
			}
		})
	}
}

func TestComposeDuplicatePath(t *testing.T) {
	svc := serviceWithAdapters("lora-a", "lora-b")
	a := adapterArtifact("lora-a", "base")
	b := adapterArtifact("lora-b", "base")
	// Force both adapters to the same on-disk path.
	a.Status.AdapterPath = "collide"
	b.Status.AdapterPath = "collide"
	deps := depsWith(modelParent("pvc"), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": a, "lora-b": b,
	})

	st := Compose(svc, deps)
	if st.ConfigErr == nil {
		t.Error("expected DuplicateAdapterPath config error")
	}
}

func TestComposeMissingArtifact(t *testing.T) {
	svc := serviceWithAdapters("lora-missing")
	// No entry in AdapterArtifacts => treated as not found.
	deps := depsWith(modelParent("pvc"), nil)

	st := Compose(svc, deps)
	if st.ConfigErr != nil {
		t.Errorf("missing artifact must be transient, not a config error: %v", st.ConfigErr)
	}
	if len(st.Adapters) != 1 || st.Adapters[0].LastError != ReasonNotFound {
		t.Errorf("expected AdapterArtifactNotFound, got %+v", st.Adapters)
	}
	if st.Ready {
		t.Error("adapters must not be ready when one is missing")
	}
}

func TestComposeNoParentDisk(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	deps := depsWith(modelParent(""), map[string]*aimv1alpha1.AIMArtifact{ // parent has no adapter PVC yet
		"lora-a": adapterArtifact("lora-a", "base"),
	})

	st := Compose(svc, deps)
	if st.AdapterDiskPVC != "" {
		t.Errorf("expected empty AdapterDiskPVC, got %q", st.AdapterDiskPVC)
	}
	if st.Ready {
		t.Error("adapters cannot be ready without a parent adapter disk")
	}
}

// TestPlanParentAdapterDisk verifies that an adapter-enabled service adds only
// spec.adapterDisk to a valid diskless parent, pinned to the UID the cache
// published, and leaves every other parent alone.
func TestPlanParentAdapterDisk(t *testing.T) {
	diskless := func() *aimv1alpha1.AIMArtifact {
		parent := modelParent("")
		parent.UID = "base-uid"
		return parent
	}
	tests := []struct {
		name    string
		service *aimv1alpha2.AIMService
		parent  *aimv1alpha1.AIMArtifact
		mutate  func(*Dependencies)
		want    bool
	}{
		{name: "diskless parent of a dynamic service", service: dynamicService(), parent: diskless(), want: true},
		{name: "diskless parent of a service with adapters", service: serviceWithAdapters("lora-a"), parent: diskless(), want: true},
		{name: "service without adapters", service: serviceWithAdapters(), parent: diskless()},
		{name: "parent not resolved", service: dynamicService()},
		{
			name:    "parent fetch failed",
			service: dynamicService(),
			parent:  diskless(),
			mutate: func(deps *Dependencies) {
				deps.ParentArtifact = &controllerutils.FetchResult[*aimv1alpha1.AIMArtifact]{Error: fmt.Errorf("boom")}
			},
		},
		{
			name:    "parent recreated under the published name",
			service: dynamicService(),
			parent:  diskless(),
			mutate:  func(deps *Dependencies) { deps.PublishedParentUID = "previous-base-uid" },
		},
		{
			name:    "parent already has a disk",
			service: dynamicService(),
			parent: func() *aimv1alpha1.AIMArtifact {
				parent := diskless()
				parent.Spec.AdapterDisk = &aimv1alpha1.AIMAdapterDisk{}
				return parent
			}(),
		},
		{
			name:    "parent terminating",
			service: dynamicService(),
			parent: func() *aimv1alpha1.AIMArtifact {
				parent := diskless()
				parent.DeletionTimestamp = &metav1.Time{}
				return parent
			}(),
		},
		{
			name:    "parent is an adapter artifact",
			service: dynamicService(),
			parent: func() *aimv1alpha1.AIMArtifact {
				parent := diskless()
				parent.Spec.Type = aimv1alpha1.ArtifactTypeAdapter
				return parent
			}(),
		},
		{
			name:    "multi-source profile",
			service: dynamicService(),
			parent:  diskless(),
			mutate: func(deps *Dependencies) {
				deps.ParentResolutionErr = fmt.Errorf("adapters require a single base model")
			},
		},
		{
			name:    "profile without the adapters feature",
			service: dynamicService(),
			parent:  diskless(),
			mutate:  func(deps *Dependencies) { deps.ProfileSupportsAdapters = ptr.To(false) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			deps := depsWith(tt.parent, nil)
			if tt.mutate != nil {
				tt.mutate(&deps)
			}
			var plan controllerutils.PlanResult
			PlanParentAdapterDisk(&plan, tt.service, deps, Compose(tt.service, deps))

			applies := plan.GetToApplyFields()
			if !tt.want {
				if len(applies) != 0 {
					t.Fatalf("planned %d field applies, want none", len(applies))
				}
				return
			}
			if len(applies) != 1 {
				t.Fatalf("planned %d field applies, want 1", len(applies))
			}
			apply := applies[0]
			if apply.FieldManagerSuffix != constants.FieldManagerSuffixAdapterDisk {
				t.Errorf("field manager suffix = %q, want %q", apply.FieldManagerSuffix, constants.FieldManagerSuffixAdapterDisk)
			}
			patch, ok := apply.Object.(*unstructured.Unstructured)
			if !ok {
				t.Fatalf("patch is %T, want *unstructured.Unstructured", apply.Object)
			}
			if patch.GetName() != "base" || patch.GetNamespace() != "default" || patch.GetUID() != "base-uid" {
				t.Errorf("patch identity = %s/%s uid %q, want default/base uid base-uid",
					patch.GetNamespace(), patch.GetName(), patch.GetUID())
			}
			wantContent := map[string]any{
				"apiVersion": aimv1alpha1.GroupVersion.String(),
				"kind":       "AIMArtifact",
				"metadata":   map[string]any{"name": "base", "namespace": "default", "uid": "base-uid"},
				"spec":       map[string]any{"adapterDisk": map[string]any{}},
			}
			if !equality.Semantic.DeepEqual(patch.Object, wantContent) {
				t.Errorf("patch = %#v, want only the identity and spec.adapterDisk {}", patch.Object)
			}
			if apply.Event == nil || apply.Event.Target != tt.parent ||
				apply.Event.Reason != constants.ReasonAdapterDiskRequested ||
				!strings.Contains(apply.Event.Message, tt.service.Name) {
				t.Errorf("event = %#v, want %s on the parent naming the service", apply.Event, constants.ReasonAdapterDiskRequested)
			}
		})
	}
}

// Mountable (Ready) is gated on the subtree, NOT on downloads: a fully staged
// adapter with no subtree-sync Job is still not mountable.
func TestNotMountableWithoutSubtree(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
	})
	deps.StagingJobs["lora-a"] = controllerutils.FetchResult[*batchv1.Job]{
		Value: succeededJob(StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID)),
	}

	st := Compose(svc, deps)
	if st.SubtreeReady {
		t.Error("subtree must not be ready without a succeeded subtree-sync job")
	}
	if st.Ready {
		t.Error("adapters must not be mountable before the subtree exists, even when all downloaded")
	}
	if !st.AllStaged {
		t.Error("AllStaged should be true once the staging job succeeded")
	}
	if st.Adapters[0].State != aimv1alpha1.AdapterStateDownloaded {
		t.Errorf("adapter state = %q, want Downloaded", st.Adapters[0].State)
	}
}

func TestComposeFailedStagingJob(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	deps := withSyncedSubtree(
		depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
			"lora-a": adapterArtifact("lora-a", "base"),
		}),
		svc,
	)
	deps.StagingJobs["lora-a"] = controllerutils.FetchResult[*batchv1.Job]{
		Value: failedJob(
			StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID),
			"BackoffLimitExceeded",
			"Job has reached the specified backoff limit",
		),
	}

	st := Compose(svc, deps)
	if len(st.Adapters) != 1 {
		t.Fatalf("expected one adapter observation, got %+v", st.Adapters)
	}
	adapter := st.Adapters[0]
	if adapter.State != aimv1alpha1.AdapterStateFailed {
		t.Errorf("adapter state = %q, want Failed", adapter.State)
	}
	const wantError = "BackoffLimitExceeded: Job has reached the specified backoff limit"
	if adapter.LastError != wantError {
		t.Errorf("adapter lastError = %q, want %q", adapter.LastError, wantError)
	}
	if st.AllStaged || st.Ready {
		t.Errorf("failed static adapter must not be staged or Ready, got %+v", st)
	}

	status := &aimv1alpha1.AIMServiceStatus{}
	DecorateStatus(status, nil, st)
	if len(status.Adapters) != 1 ||
		status.Adapters[0].State != aimv1alpha1.AdapterStateFailed ||
		status.Adapters[0].LastError != wantError {
		t.Errorf("failed adapter status not propagated: %+v", status.Adapters)
	}

	var plan controllerutils.PlanResult
	Plan(&plan, svc, deps, st, nil)
	for _, obj := range plan.GetToApply() {
		if job, ok := obj.(*batchv1.Job); ok &&
			job.Name == StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID) {
			t.Error("failed staging Job must remain terminal until retry policy is explicitly defined")
		}
	}
}

// Once the subtree-sync Job succeeds the service is mountable (MountReady) even
// before downloads finish. Whether that mountable state gates the ISVC (Ready)
// then depends on the adapter mode: dynamic loads asynchronously (Ready ==
// mountable), while static must wait for downloads because the runtime
// enumerates the adapter directory once at launch.
func TestMountableWhenSubtreeEnsured(t *testing.T) {
	mkDeps := func(svc *aimv1alpha2.AIMService) Dependencies {
		return withSyncedSubtree(
			depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
				"lora-a": adapterArtifact("lora-a", "base"),
			}),
			svc,
		)
	}

	t.Run("dynamic is Ready once mountable", func(t *testing.T) {
		svc := serviceWithAdapters("lora-a")
		svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
		st := Compose(svc, mkDeps(svc))
		if !st.SubtreeReady {
			t.Error("expected SubtreeReady once the subtree-sync job succeeded")
		}
		if !st.MountReady {
			t.Errorf("expected MountReady once the subtree exists, got %+v", st)
		}
		if !st.Ready {
			t.Errorf("dynamic mode should gate on mountable only, got %+v", st)
		}
		if st.AllStaged {
			t.Error("AllStaged must be false while the adapter has not been staged yet")
		}
	})

	t.Run("static waits for downloads", func(t *testing.T) {
		svc := serviceWithAdapters("lora-a") // static is the default
		st := Compose(svc, mkDeps(svc))
		if !st.MountReady {
			t.Errorf("expected MountReady once the subtree exists, got %+v", st)
		}
		if st.Ready {
			t.Errorf("static mode must not be Ready until downloads complete, got %+v", st)
		}
	})
}

// In static mode, once every declared adapter is Downloaded the service becomes
// Ready (the runtime will see them all at launch).
func TestStaticReadyWhenAllStaged(t *testing.T) {
	svc := serviceWithAdapters("lora-a") // static is the default
	deps := withSyncedSubtree(
		depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
			"lora-a": adapterArtifact("lora-a", "base"),
		}),
		svc,
	)
	deps.StagingJobs["lora-a"] = controllerutils.FetchResult[*batchv1.Job]{
		Value: succeededJob(StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID)),
	}

	st := Compose(svc, deps)
	if !st.AllStaged {
		t.Errorf("AllStaged should be true once the staging job succeeded, got %+v", st)
	}
	if !st.Ready {
		t.Errorf("static mode should be Ready once all adapters are staged, got %+v", st)
	}
}

// A profile that does not advertise the LoRA feature must reject the service's
// adapters up front rather than staging bytes the runtime would silently ignore.
func TestComposeRejectsProfileWithoutAdapterFeature(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	deps := withSyncedSubtree(
		depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
			"lora-a": adapterArtifact("lora-a", "base"),
		}),
		svc,
	)
	no := false
	deps.ProfileSupportsAdapters = &no

	st := Compose(svc, deps)
	if st.ConfigErr == nil {
		t.Fatal("expected ConfigErr when the profile does not advertise adapter support")
	}
	if !strings.Contains(st.ConfigErr.Error(), "profileOverrides.features") {
		t.Errorf("error must explain the explicit override escape hatch, got %q", st.ConfigErr)
	}
	if st.Ready {
		t.Errorf("must not be Ready when config is invalid, got %+v", st)
	}
}

// When the profile advertises the feature (and nil = unknown also allowed), the
// service proceeds normally.
func TestComposeAllowsProfileWithAdapterFeature(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
	deps := withSyncedSubtree(
		depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
			"lora-a": adapterArtifact("lora-a", "base"),
		}),
		svc,
	)
	yes := true
	deps.ProfileSupportsAdapters = &yes

	st := Compose(svc, deps)
	if st.ConfigErr != nil {
		t.Fatalf("unexpected ConfigErr: %v", st.ConfigErr)
	}
	if !st.Ready {
		t.Errorf("expected Ready (dynamic, mountable, feature supported), got %+v", st)
	}
}

// A terminal base-model resolution error (e.g. multiple model sources) surfaces
// as a config error on the adapter state.
func TestComposeSurfacesParentResolutionError(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
	})
	deps.ParentResolutionErr = fmt.Errorf("multiple model sources")

	st := Compose(svc, deps)
	if st.ConfigErr == nil {
		t.Fatal("expected ConfigErr from ParentResolutionErr")
	}
}

func TestHealthStates(t *testing.T) {
	t.Run("config error is failed", func(t *testing.T) {
		h := Health(State{ConfigErr: fmt.Errorf("bad")}, 1)
		if h.State != constants.AIMStatusFailed {
			t.Errorf("state = %q, want Failed", h.State)
		}
	})
	t.Run("no disk is progressing", func(t *testing.T) {
		for _, tc := range []struct {
			st          State
			wantMessage string
		}{
			{st: State{}, wantMessage: "Waiting for the base model AIMArtifact to resolve"},
			{st: State{ParentName: "base"}, wantMessage: "Waiting for base model AIMArtifact base to get spec.adapterDisk"},
			{
				st:          State{ParentName: "base", ParentRequestsAdapterDisk: true},
				wantMessage: "Waiting for base model AIMArtifact base to create its adapter disk PVC",
			},
			{
				st: State{ParentName: "base", ParentRequestsAdapterDisk: true, ParentBlocker: "exceeded quota: storage"},
				wantMessage: "Waiting for base model AIMArtifact base to create its adapter disk PVC; " +
					"AIMArtifact base: exceeded quota: storage",
			},
		} {
			h := Health(tc.st, 1)
			if h.State != constants.AIMStatusProgressing || h.Reason != ReasonParentLacksDisk || h.Message != tc.wantMessage {
				t.Errorf("got state=%q reason=%q message=%q, want Progressing/%s %q",
					h.State, h.Reason, h.Message, ReasonParentLacksDisk, tc.wantMessage)
			}
		}
	})
	t.Run("subtree not ready is progressing", func(t *testing.T) {
		h := Health(State{AdapterDiskPVC: "pvc", AdapterDiskPVCUID: "uid"}, 1)
		if h.State != constants.AIMStatusProgressing || h.Reason != ReasonSubtreeProvisioning {
			t.Errorf("got state=%q reason=%q, want Progressing/%s", h.State, h.Reason, ReasonSubtreeProvisioning)
		}
	})
	t.Run("pending adapter disk PVC is named", func(t *testing.T) {
		h := Health(State{AdapterDiskPVC: "pvc", AdapterDiskPVCUID: "uid", AdapterDiskPVCPending: true}, 1)
		if h.Reason != ReasonSubtreeProvisioning || !strings.Contains(h.Message, "adapter disk PVC pvc to bind") ||
			!strings.Contains(h.Message, "ReadWriteMany") {
			t.Errorf("got reason=%q message=%q, want %s naming the pending PVC", h.Reason, h.Message, ReasonSubtreeProvisioning)
		}
	})
	t.Run("held move names a pending PVC and the parent's blocker", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			pending     bool
			wantMessage []string
			denyMessage []string
		}{
			{
				name:    "pending",
				pending: true,
				wantMessage: []string{
					"serving adapters from PVC old-pvc", "waiting for PVC new-pvc to bind", "ReadWriteMany",
					"AIMArtifact base: exceeded quota: storage",
				},
			},
			{
				name:        "bound",
				wantMessage: []string{"serving adapters from PVC old-pvc"},
				denyMessage: []string{"to bind", "ReadWriteMany", "AIMArtifact base:"},
			},
		} {
			h := Health(State{
				AdapterDiskPVC:        "new-pvc",
				AdapterDiskPVCUID:     "uid",
				AdapterDiskPVCPending: tc.pending,
				HeldAdapterDiskPVC:    "old-pvc",
				ParentName:            "base",
				ParentBlocker:         "exceeded quota: storage",
			}, 1)
			if h.State != constants.AIMStatusReady || h.Reason != ReasonStaging {
				t.Errorf("%s: got state=%q reason=%q, want Ready/%s", tc.name, h.State, h.Reason, ReasonStaging)
			}
			for _, want := range tc.wantMessage {
				if !strings.Contains(h.Message, want) {
					t.Errorf("%s: message %q does not contain %q", tc.name, h.Message, want)
				}
			}
			for _, deny := range tc.denyMessage {
				if strings.Contains(h.Message, deny) {
					t.Errorf("%s: message %q unexpectedly contains %q", tc.name, h.Message, deny)
				}
			}
		}
	})
	t.Run("ready while staging once subtree exists", func(t *testing.T) {
		st := State{
			AdapterDiskPVC:    "pvc",
			AdapterDiskPVCUID: "uid",
			SubtreeReady:      true,
			Ready:             true,
			Adapters:          []Observation{{Name: "a", State: aimv1alpha1.AdapterStatePending}},
		}
		h := Health(st, 1)
		if h.State != constants.AIMStatusReady || h.Reason != ReasonStaging {
			t.Errorf("got state=%q reason=%q, want Ready/%s", h.State, h.Reason, ReasonStaging)
		}
	})
	t.Run("ready when all staged", func(t *testing.T) {
		st := State{
			AdapterDiskPVC:    "pvc",
			AdapterDiskPVCUID: "uid",
			SubtreeReady:      true,
			AllStaged:         true,
			Ready:             true,
			Adapters:          []Observation{{Name: "a", State: aimv1alpha1.AdapterStateDownloaded}},
		}
		h := Health(st, 1)
		if h.State != constants.AIMStatusReady || h.Reason != ReasonStaged {
			t.Errorf("got state=%q reason=%q, want Ready/%s", h.State, h.Reason, ReasonStaged)
		}
	})
}

func TestPlanSyncsSubtreeThenStages(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
	})
	st := Compose(svc, deps)

	var plan controllerutils.PlanResult
	Plan(&plan, svc, deps, st, nil)

	var sawSync, sawStage bool
	for _, obj := range plan.GetToApply() {
		job, ok := obj.(*batchv1.Job)
		if !ok {
			continue
		}
		switch job.Name {
		case SubtreeSyncJobName(svc, testAdapterPVC, testAdapterPVCUID):
			sawSync = true
		case StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID):
			sawStage = true
		}
	}
	if !sawSync {
		t.Error("Plan must emit the subtree-sync job when the declared set has not been synced yet")
	}
	if !sawStage {
		t.Error("Plan must emit a staging job for a ready, undownloaded adapter")
	}
}

// Once the current set has been synced (recorded on status) and the Job is gone,
// Plan must not re-create it — otherwise it would loop forever.
func TestPlanSkipsSyncWhenAlreadySynced(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
	})
	// Mark the declared set as already synced on status.
	svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(svc, testAdapterPVC, testAdapterPVCUID)
	svc.Status.AdapterDiskPersistentVolumeClaim = testAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testAdapterPVCUID
	st := Compose(svc, deps)

	var plan controllerutils.PlanResult
	Plan(&plan, svc, deps, st, nil)

	for _, obj := range plan.GetToApply() {
		if job, ok := obj.(*batchv1.Job); ok && job.Name == SubtreeSyncJobName(svc, testAdapterPVC, testAdapterPVCUID) {
			t.Error("Plan must not re-emit the subtree-sync job once the set is recorded as synced")
		}
	}
}

// Removing an adapter changes the desired key, so a fresh sync Job is planned to
// prune the dropped directory.
func TestPlanReSyncsOnAdapterRemoval(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
	})
	// Status reflects a previously-synced set that included a now-removed adapter.
	twoAdapters := serviceWithAdapters("lora-a", "lora-b")
	svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(twoAdapters, testAdapterPVC, testAdapterPVCUID)
	svc.Status.AdapterDiskPersistentVolumeClaim = testAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testAdapterPVCUID
	st := Compose(svc, deps)

	var plan controllerutils.PlanResult
	Plan(&plan, svc, deps, st, nil)

	var sawSync bool
	for _, obj := range plan.GetToApply() {
		if job, ok := obj.(*batchv1.Job); ok && job.Name == SubtreeSyncJobName(svc, testAdapterPVC, testAdapterPVCUID) {
			sawSync = true
		}
	}
	if !sawSync {
		t.Error("Plan must re-emit the subtree-sync job when the declared set changed (removal)")
	}
}

func TestBuildSubtreeSyncJobContract(t *testing.T) {
	svc := serviceWithAdapters("lora-a", "lora-b")
	job := BuildSubtreeSyncJob(svc, modelParent(testAdapterPVC), testAdapterPVC, testAdapterPVCUID, nil)
	container := job.Spec.Template.Spec.Containers[0]

	if container.Command[0] != "/adapter-subtree-sync.sh" {
		t.Errorf("command = %v, want /adapter-subtree-sync.sh", container.Command)
	}
	env := map[string]string{}
	for _, e := range container.Env {
		env[e.Name] = e.Value
	}
	if env["SERVICE_ID"] != string(svc.UID) {
		t.Errorf("SERVICE_ID = %q, want %q", env["SERVICE_ID"], svc.UID)
	}
	if env["ADAPTER_PVC_ROOT"] != constants.AIMAdapterPVCRoot {
		t.Errorf("ADAPTER_PVC_ROOT = %q, want %q", env["ADAPTER_PVC_ROOT"], constants.AIMAdapterPVCRoot)
	}
	if env["KEEP_ADAPTER_PATHS"] != "lora-a,lora-b" {
		t.Errorf("KEEP_ADAPTER_PATHS = %q, want sorted keep-list lora-a,lora-b", env["KEEP_ADAPTER_PATHS"])
	}
	if job.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName != testAdapterPVC {
		t.Error("subtree-sync job must mount the adapter disk PVC read-write")
	}
	if job.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ReadOnly {
		t.Error("subtree-sync job must mount the adapter disk read-write (it creates/prunes dirs)")
	}
}

func TestStagingJobNameDeterministicAndScoped(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	n1 := StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID)
	n2 := StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID)
	if n1 != n2 {
		t.Errorf("staging job name not deterministic: %q != %q", n1, n2)
	}
	if StagingJobName(svc, "lora-b", testAdapterPVC, testAdapterPVCUID) == n1 {
		t.Error("different adapters must yield different job names")
	}

	other := serviceWithAdapters("lora-a")
	other.UID = types.UID("svc-uid-2")
	if StagingJobName(other, "lora-a", testAdapterPVC, testAdapterPVCUID) == n1 {
		t.Error("different service UIDs must yield different job names")
	}
	if StagingJobName(svc, "lora-a", "replacement-pvc", "replacement-uid") == n1 {
		t.Error("different adapter-disk PVCs must yield different job names")
	}
}

func TestStorageBindingChangesSyncGeneration(t *testing.T) {
	svc := serviceWithAdapters("lora-a")

	oldKey := desiredAdapterKey(svc, testOldAdapterPVC, testOldAdapterPVCUID)
	newKey := desiredAdapterKey(svc, testNewAdapterPVC, testNewAdapterPVCUID)
	if oldKey == newKey {
		t.Fatal("different adapter-disk PVCs must produce different desired keys")
	}
	if SubtreeSyncJobName(svc, testOldAdapterPVC, testOldAdapterPVCUID) ==
		SubtreeSyncJobName(svc, testNewAdapterPVC, testNewAdapterPVCUID) {
		t.Error("different adapter-disk PVCs must produce different subtree-sync jobs")
	}
	if StagingJobName(svc, "lora-a", testOldAdapterPVC, testOldAdapterPVCUID) ==
		StagingJobName(svc, "lora-a", testNewAdapterPVC, testNewAdapterPVCUID) {
		t.Error("different adapter-disk PVCs must produce different staging jobs")
	}

	svc.Status.AdapterSubtreeSyncKey = oldKey
	svc.Status.AdapterDiskPersistentVolumeClaim = testOldAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testOldAdapterPVCUID
	deps := depsWith(modelParent(testNewAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": logicalAdapterArtifact("org/base"),
	})
	deps.AdapterDiskPVCUID = testNewAdapterPVCUID
	st := Compose(svc, deps)
	if st.DesiredKey != newKey {
		t.Errorf("DesiredKey = %q, want new binding key %q", st.DesiredKey, newKey)
	}
	if st.SyncedKey != oldKey {
		t.Errorf("SyncedKey = %q, want old binding key %q", st.SyncedKey, oldKey)
	}
	if st.DesiredKey == st.SyncedKey {
		t.Error("a replacement PVC must require subtree synchronization")
	}
	if st.SubtreeReady {
		t.Error("a sync from the old PVC must not mark the replacement PVC subtree ready")
	}
	if st.BindingSwitchable || st.MountedAdapterDiskPVC() != testOldAdapterPVC || PreserveExistingMount(svc, st) {
		t.Errorf("switchable = %v, mounted = %q, preserve = %v; want the ISVC to keep mounting old-pvc",
			st.BindingSwitchable, st.MountedAdapterDiskPVC(), PreserveExistingMount(svc, st))
	}
}

func TestSameNamePVCRecreationChangesStorageGeneration(t *testing.T) {
	svc := serviceWithAdapters("lora-a")

	oldKey := desiredAdapterKey(svc, testAdapterPVC, testOldAdapterPVCUID)
	newKey := desiredAdapterKey(svc, testAdapterPVC, testNewAdapterPVCUID)
	if oldKey == newKey {
		t.Fatal("same-name PVC recreation must change the desired key")
	}
	if SubtreeSyncJobName(svc, testAdapterPVC, testOldAdapterPVCUID) ==
		SubtreeSyncJobName(svc, testAdapterPVC, testNewAdapterPVCUID) {
		t.Error("same-name PVC recreation must produce a new subtree-sync job")
	}
	if StagingJobName(svc, "lora-a", testAdapterPVC, testOldAdapterPVCUID) ==
		StagingJobName(svc, "lora-a", testAdapterPVC, testNewAdapterPVCUID) {
		t.Error("same-name PVC recreation must produce a new staging job")
	}

	svc.Status.AdapterSubtreeSyncKey = oldKey
	svc.Status.AdapterDiskPersistentVolumeClaim = testAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testOldAdapterPVCUID
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": logicalAdapterArtifact("org/base"),
	})
	deps.AdapterDiskPVCUID = testNewAdapterPVCUID

	st := Compose(svc, deps)
	if !st.StorageBindingChanged || st.SubtreeReady {
		t.Errorf("replacement state = changed:%v ready:%v, want changed and not ready",
			st.StorageBindingChanged, st.SubtreeReady)
	}
}

func TestFetchSelectsJobsForFreshStorageBinding(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("register core API: %v", err)
	}
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatalf("register batch API: %v", err)
	}
	if err := aimv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("register AIM API: %v", err)
	}

	svc := serviceWithAdapters("lora-a")
	svc.Status.AdapterDiskPersistentVolumeClaim = testOldAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testOldAdapterPVCUID
	parent := modelParent(testNewAdapterPVC)
	adapter := logicalAdapterArtifact("org/base")
	newPVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: testNewAdapterPVC, Namespace: "default", UID: types.UID(testNewAdapterPVCUID)},
	}
	oldStage := succeededJob(StagingJobName(svc, adapter.Name, testOldAdapterPVC, testOldAdapterPVCUID))
	newStage := succeededJob(StagingJobName(svc, adapter.Name, testNewAdapterPVC, testNewAdapterPVCUID))
	oldSync := succeededJob(SubtreeSyncJobName(svc, testOldAdapterPVC, testOldAdapterPVCUID))
	newSync := succeededJob(SubtreeSyncJobName(svc, testNewAdapterPVC, testNewAdapterPVCUID))

	c := fakeclient.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(parent, adapter, newPVC, oldStage, newStage, oldSync, newSync).
		Build()

	deps := Fetch(context.Background(), c, svc, ParentRef{Name: parent.Name, UID: "published-uid"})
	if deps.PublishedParentUID != "published-uid" {
		t.Errorf("PublishedParentUID = %q, want published-uid", deps.PublishedParentUID)
	}
	stage := deps.StagingJobs[adapter.Name]
	if !stage.OK() || stage.Value == nil || stage.Value.Name != newStage.Name {
		t.Fatalf("Fetch selected staging Job %+v, want %s", stage.Value, newStage.Name)
	}
	if !deps.SubtreeSyncJob.OK() || deps.SubtreeSyncJob.Value == nil ||
		deps.SubtreeSyncJob.Value.Name != newSync.Name {
		t.Fatalf("Fetch selected subtree-sync Job %+v, want %s", deps.SubtreeSyncJob.Value, newSync.Name)
	}
}

// TestFetchAndComposeReportAdapterDiskBlockers verifies that the state carries what
// keeps the adapter disk from becoming usable: the parent's DependenciesReachable
// failure and an unbound adapter disk PVC.
func TestFetchAndComposeReportAdapterDiskBlockers(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("register core API: %v", err)
	}
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatalf("register batch API: %v", err)
	}
	if err := aimv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("register AIM API: %v", err)
	}

	for _, tt := range []struct {
		name        string
		reachable   metav1.ConditionStatus
		phase       corev1.PersistentVolumeClaimPhase
		wantBlocker string
		wantPending bool
	}{
		{name: "healthy parent with bound disk", reachable: metav1.ConditionTrue, phase: corev1.ClaimBound},
		{
			name: "parent cannot create its PVC", reachable: metav1.ConditionFalse, phase: corev1.ClaimBound,
			wantBlocker: "exceeded quota",
		},
		{name: "unbound adapter disk", reachable: metav1.ConditionTrue, phase: corev1.ClaimPending, wantPending: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := dynamicService()
			parent := modelParent("adapters-pvc")
			parent.Spec.AdapterDisk = &aimv1alpha1.AIMAdapterDisk{}
			parent.Status.Conditions = []metav1.Condition{{
				Type:    controllerutils.ConditionTypeDependenciesReachable,
				Status:  tt.reachable,
				Reason:  "Test",
				Message: tt.wantBlocker,
			}}
			pvc := &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Name: "adapters-pvc", Namespace: "default", UID: types.UID(testAdapterPVCUID)},
				Status:     corev1.PersistentVolumeClaimStatus{Phase: tt.phase},
			}
			c := fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(parent, pvc).Build()

			st := Compose(svc, Fetch(context.Background(), c, svc, ParentRef{Name: parent.Name}))
			if st.ParentBlocker != tt.wantBlocker || st.AdapterDiskPVCPending != tt.wantPending {
				t.Errorf("ParentBlocker=%q AdapterDiskPVCPending=%v, want %q and %v",
					st.ParentBlocker, st.AdapterDiskPVCPending, tt.wantBlocker, tt.wantPending)
			}
		})
	}
}

// While the resolved parent publishes no adapter disk PVC, the service keeps the
// recorded one mounted. When that PVC belongs to another artifact, the service
// stays Ready on it and says what the parent is waiting for.
func TestFetchAndComposeReportParentWithoutAdapterDisk(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("register core API: %v", err)
	}
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatalf("register batch API: %v", err)
	}
	if err := aimv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("register AIM API: %v", err)
	}

	newParent := func(disk bool, blocker string) *aimv1alpha1.AIMArtifact {
		parent := modelParent("")
		parent.UID = "replacement-uid"
		if disk {
			parent.Spec.AdapterDisk = &aimv1alpha1.AIMAdapterDisk{}
		}
		if blocker != "" {
			parent.Status.Conditions = []metav1.Condition{{
				Type:    controllerutils.ConditionTypeDependenciesReachable,
				Status:  metav1.ConditionFalse,
				Reason:  "Test",
				Message: blocker,
			}}
		}
		return parent
	}
	publishing := newParent(true, "")
	publishing.Status.AdapterPersistentVolumeClaim = testOldAdapterPVC
	previous := newParent(true, "")
	previous.UID = "previous-uid"
	partial := serviceWithAdapters("lora-a", "lora-b")
	partial.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
	keptMounted := "Keeping previous adapter disk PVC " + testOldAdapterPVC + " mounted"
	for _, tt := range []struct {
		name         string
		parent       *aimv1alpha1.AIMArtifact
		recorded     string
		service      *aimv1alpha2.AIMService
		wantAwaiting bool
		wantMessage  []string
	}{
		{
			name:         "adapter disk PVC rejected",
			parent:       newParent(true, "exceeded quota: storage"),
			wantAwaiting: true,
			wantMessage: []string{
				keptMounted + " (1/1 adapter(s) staged). " +
					"Waiting for base model AIMArtifact base to create its adapter disk PVC; " +
					"AIMArtifact base: exceeded quota: storage",
			},
		},
		{
			name:         "no adapter disk declared yet",
			parent:       newParent(false, ""),
			wantAwaiting: true,
			wantMessage:  []string{keptMounted, "Waiting for base model AIMArtifact base to get spec.adapterDisk"},
		},
		{
			name:         "same-name parent recreated",
			parent:       newParent(true, ""),
			recorded:     aimartifact.GenerateAdapterPvcName(previous),
			wantAwaiting: true,
			wantMessage:  []string{"Keeping previous adapter disk PVC " + aimartifact.GenerateAdapterPvcName(previous) + " mounted"},
		},
		{
			name:         "partially staged",
			parent:       newParent(true, ""),
			service:      partial,
			wantAwaiting: true,
			wantMessage:  []string{keptMounted + " (1/2 adapter(s) staged)"},
		},
		{
			name:         "no adapters declared",
			parent:       newParent(true, ""),
			service:      dynamicService(),
			wantAwaiting: true,
			wantMessage:  []string{keptMounted + " (no adapters declared)"},
		},
		{
			name:        "recorded PVC is the parent's own",
			parent:      newParent(true, ""),
			recorded:    aimartifact.GenerateAdapterPvcName(newParent(true, "")),
			wantMessage: []string{"All 1 adapter(s) staged"},
		},
		{
			name:        "parent publishes the recorded PVC",
			parent:      publishing,
			wantMessage: []string{"All 1 adapter(s) staged"},
		},
		{
			name:        "parent not resolved",
			wantMessage: []string{"All 1 adapter(s) staged"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			recorded := testOldAdapterPVC
			if tt.recorded != "" {
				recorded = tt.recorded
			}
			svc := tt.service
			if svc == nil {
				svc = serviceWithAdapters("lora-a")
			}
			svc.Status.AdapterDiskPersistentVolumeClaim = recorded
			svc.Status.AdapterDiskPersistentVolumeClaimUID = testOldAdapterPVCUID
			svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(svc, recorded, testOldAdapterPVCUID)
			if len(svc.Spec.Adapters) > 0 {
				svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{statusAdapter("lora-a")}
			}

			objects := []client.Object{
				adapterArtifact("lora-a", "base"),
				adapterArtifact("lora-b", "base"),
				&corev1.PersistentVolumeClaim{
					ObjectMeta: metav1.ObjectMeta{Name: recorded, Namespace: "default", UID: types.UID(testOldAdapterPVCUID)},
					Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
				},
			}
			var ref ParentRef
			if tt.parent != nil {
				objects = append(objects, tt.parent)
				ref = ParentRef{Name: tt.parent.Name, UID: tt.parent.UID}
			}
			c := fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()

			st := Compose(svc, Fetch(context.Background(), c, svc, ref))
			if st.AwaitingParentAdapterDisk != tt.wantAwaiting {
				t.Errorf("AwaitingParentAdapterDisk = %v, want %v", st.AwaitingParentAdapterDisk, tt.wantAwaiting)
			}
			if st.MountedAdapterDiskPVC() != recorded || PreserveExistingMount(svc, st) || !st.Ready {
				t.Fatalf("mounted = %q, preserve = %v, ready = %v; want the ISVC ready on %s",
					st.MountedAdapterDiskPVC(), PreserveExistingMount(svc, st), st.Ready, recorded)
			}
			status := svc.Status.DeepCopy()
			DecorateStatus(status, nil, st)
			if status.AdapterDiskPersistentVolumeClaim != recorded || status.AdapterDiskPersistentVolumeClaimUID != testOldAdapterPVCUID {
				t.Errorf("recorded adapter disk = %s (%s), want %s (%s)", status.AdapterDiskPersistentVolumeClaim,
					status.AdapterDiskPersistentVolumeClaimUID, recorded, testOldAdapterPVCUID)
			}
			health := Health(st, len(svc.Spec.Adapters))
			wantReason := ReasonStaged
			if tt.wantAwaiting {
				wantReason = ReasonStaging
			}
			if health.State != constants.AIMStatusReady || health.Reason != wantReason {
				t.Errorf("health = %s/%s, want Ready/%s", health.State, health.Reason, wantReason)
			}
			for _, want := range tt.wantMessage {
				if !strings.Contains(health.Message, want) {
					t.Errorf("health message %q does not contain %q", health.Message, want)
				}
			}
		})
	}
}

// A move to a parent's adapter disk PVC that stays Pending holds on the recorded
// disk, and the service says the new PVC is unbound and why.
func TestFetchAndComposeHoldsMoveToPendingAdapterDisk(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("register core API: %v", err)
	}
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatalf("register batch API: %v", err)
	}
	if err := aimv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("register AIM API: %v", err)
	}

	svc := serviceWithAdapters("lora-a")
	svc.Status.AdapterDiskPersistentVolumeClaim = testOldAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testOldAdapterPVCUID
	svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(svc, testOldAdapterPVC, testOldAdapterPVCUID)
	svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{statusAdapter("lora-a")}

	parent := modelParent(testNewAdapterPVC)
	parent.Spec.AdapterDisk = &aimv1alpha1.AIMAdapterDisk{}
	parent.Status.Conditions = []metav1.Condition{{
		Type:    controllerutils.ConditionTypeDependenciesReachable,
		Status:  metav1.ConditionFalse,
		Reason:  "Test",
		Message: "waiting for adapter disk PVC to bind",
	}}
	c := fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(
		parent,
		adapterArtifact("lora-a", "base"),
		&corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: testOldAdapterPVC, Namespace: "default", UID: types.UID(testOldAdapterPVCUID)},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
		},
		&corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: testNewAdapterPVC, Namespace: "default", UID: types.UID(testNewAdapterPVCUID)},
			Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimPending},
		},
	).Build()

	st := Compose(svc, Fetch(context.Background(), c, svc, ParentRef{Name: parent.Name}))
	if st.HeldAdapterDiskPVC != testOldAdapterPVC || !st.AdapterDiskPVCPending || st.MountedAdapterDiskPVC() != testOldAdapterPVC {
		t.Fatalf("held = %q, pending = %v, mounted = %q; want the move held on %s with %s pending",
			st.HeldAdapterDiskPVC, st.AdapterDiskPVCPending, st.MountedAdapterDiskPVC(), testOldAdapterPVC, testNewAdapterPVC)
	}
	health := Health(st, len(svc.Spec.Adapters))
	if health.State != constants.AIMStatusReady || health.Reason != ReasonStaging {
		t.Errorf("health = %s/%s, want Ready/%s", health.State, health.Reason, ReasonStaging)
	}
	for _, want := range []string{
		"serving adapters from PVC " + testOldAdapterPVC,
		"waiting for PVC " + testNewAdapterPVC + " to bind", "ReadWriteMany",
		"AIMArtifact base: waiting for adapter disk PVC to bind",
	} {
		if !strings.Contains(health.Message, want) {
			t.Errorf("health message %q does not contain %q", health.Message, want)
		}
	}
}

// A staged adapter stays Downloaded after its finished staging Job is
// garbage-collected, so it is not staged again; a new disk has no such record.
func TestComposeKeepsStagedAdapterAfterStagingJobCleanup(t *testing.T) {
	for _, tt := range []struct {
		name          string
		recordedPVC   string
		recorded      bool
		recordedState aimv1alpha1.AIMAdapterState
		wantState     aimv1alpha1.AIMAdapterState
	}{
		{name: "staged on the current disk", recordedPVC: testAdapterPVC, recorded: true, wantState: aimv1alpha1.AdapterStateDownloaded},
		{name: "loaded on the current disk", recordedPVC: testAdapterPVC, recorded: true, recordedState: aimv1alpha1.AdapterStateLoaded, wantState: aimv1alpha1.AdapterStateDownloaded},
		{name: "staged on the previous disk", recordedPVC: testOldAdapterPVC, recorded: true, wantState: aimv1alpha1.AdapterStatePending},
		{name: "never staged", recordedPVC: testAdapterPVC, wantState: aimv1alpha1.AdapterStatePending},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceWithAdapters("lora-a")
			svc.Status.AdapterDiskPersistentVolumeClaim = tt.recordedPVC
			svc.Status.AdapterDiskPersistentVolumeClaimUID = testAdapterPVCUID
			svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(svc, tt.recordedPVC, testAdapterPVCUID)
			if tt.recorded {
				recorded := statusAdapter("lora-a")
				if tt.recordedState != "" {
					recorded.State = tt.recordedState
				}
				svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{recorded}
			}
			deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
				"lora-a": adapterArtifact("lora-a", "base"),
			})
			deps.StagingJobs["lora-a"] = controllerutils.FetchResult[*batchv1.Job]{
				Error: apierrors.NewNotFound(batchv1.Resource("jobs"), "stage"),
			}

			st := Compose(svc, deps)
			if got := st.Adapters[0].State; got != tt.wantState {
				t.Fatalf("adapter state = %q, want %q", got, tt.wantState)
			}
			var plan controllerutils.PlanResult
			Plan(&plan, svc, deps, st, nil)
			staging := StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID)
			planned := slices.ContainsFunc(plan.GetToApply(), func(obj client.Object) bool { return obj.GetName() == staging })
			if wantPlanned := tt.wantState != aimv1alpha1.AdapterStateDownloaded; planned != wantPlanned {
				t.Errorf("staging Job planned = %v, want %v", planned, wantPlanned)
			}
		})
	}
}

// A move to another adapter disk keeps the InferenceService on the recorded disk
// until every adapter Downloaded there is Downloaded on the new one, unless the
// recorded disk is gone.
func TestComposeHoldsAdapterDiskMoveUntilStaged(t *testing.T) {
	running := func(name string) *batchv1.Job {
		return &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}}
	}
	for _, tt := range []struct {
		name         string
		service      *aimv1alpha2.AIMService
		jobs         map[string]*batchv1.Job
		unreadyB     bool
		unserved     string
		recordedGone bool
		syncing      bool
		wantHeld     bool
		wantMessage  string
	}{
		{name: "subtree sync on the new disk running", service: serviceWithAdapters("lora-a", "lora-b"), syncing: true, wantHeld: true},
		{name: "nothing staged on the new disk", service: serviceWithAdapters("lora-a", "lora-b"), wantHeld: true},
		{
			name: "one adapter still downloading", service: serviceWithAdapters("lora-a", "lora-b"),
			jobs: map[string]*batchv1.Job{"lora-a": succeededJob("a"), "lora-b": running("b")}, wantHeld: true,
		},
		{
			name: "staging failed on the new disk", service: serviceWithAdapters("lora-a", "lora-b"),
			jobs: map[string]*batchv1.Job{"lora-a": succeededJob("a"), "lora-b": failedJob("b", "BackoffLimitExceeded", "")}, wantHeld: true,
			wantMessage: "staging failed on PVC " + testNewAdapterPVC + " for lora-b",
		},
		{
			name:    "staging failed on the new disk for an adapter the recorded disk does not serve",
			service: serviceWithAdapters("lora-a", "lora-b"), unserved: "lora-b",
			jobs: map[string]*batchv1.Job{"lora-a": succeededJob("a"), "lora-b": failedJob("b", "BackoffLimitExceeded", "")},
		},
		{
			name:    "an adapter not yet staged on the recorded disk does not hold the move",
			service: serviceWithAdapters("lora-a", "lora-b"), unserved: "lora-b",
			jobs: map[string]*batchv1.Job{"lora-a": succeededJob("a"), "lora-b": running("b")},
		},
		{
			name: "every adapter staged", service: serviceWithAdapters("lora-a", "lora-b"),
			jobs: map[string]*batchv1.Job{"lora-a": succeededJob("a"), "lora-b": succeededJob("b")},
		},
		{
			name: "an adapter whose artifact is not Ready does not hold the move", service: serviceWithAdapters("lora-a", "lora-b"),
			jobs: map[string]*batchv1.Job{"lora-a": succeededJob("a")}, unreadyB: true,
		},
		{name: "dynamic service without adapters", service: dynamicService()},
		{name: "recorded disk gone", service: serviceWithAdapters("lora-a", "lora-b"), recordedGone: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := tt.service
			svc.Status.AdapterDiskPersistentVolumeClaim = testOldAdapterPVC
			svc.Status.AdapterDiskPersistentVolumeClaimUID = testOldAdapterPVCUID
			svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(svc, testOldAdapterPVC, testOldAdapterPVCUID)
			for i := range svc.Spec.Adapters {
				if name := svc.Spec.Adapters[i].Name; name != tt.unserved {
					svc.Status.Adapters = append(svc.Status.Adapters, statusAdapter(name))
				}
			}
			artifacts := map[string]*aimv1alpha1.AIMArtifact{}
			for i := range svc.Spec.Adapters {
				name := svc.Spec.Adapters[i].Name
				artifacts[name] = adapterArtifact(name, "base")
			}
			if tt.unreadyB {
				artifacts["lora-b"].Status.Status = constants.AIMStatusProgressing
			}
			deps := depsWith(modelParent(testNewAdapterPVC), artifacts)
			deps.AdapterDiskPVCUID = testNewAdapterPVCUID
			deps.RecordedAdapterDiskGone = tt.recordedGone
			if !tt.syncing {
				deps = withSyncedSubtree(deps, svc)
			}
			for name, job := range tt.jobs {
				deps.StagingJobs[name] = controllerutils.FetchResult[*batchv1.Job]{Value: job}
			}

			st := Compose(svc, deps)
			wantMounted := testNewAdapterPVC
			if tt.wantHeld {
				wantMounted = testOldAdapterPVC
			}
			if st.BindingSwitchable == tt.wantHeld || st.MountedAdapterDiskPVC() != wantMounted || PreserveExistingMount(svc, st) {
				t.Fatalf("switchable = %v, mounted = %q, preserve = %v; want switchable %v and the ISVC on %s",
					st.BindingSwitchable, st.MountedAdapterDiskPVC(), PreserveExistingMount(svc, st), !tt.wantHeld, wantMounted)
			}
			status := svc.Status.DeepCopy()
			DecorateStatus(status, nil, st)
			if status.AdapterDiskPersistentVolumeClaim != wantMounted {
				t.Errorf("recorded adapter disk = %q, want %s", status.AdapterDiskPersistentVolumeClaim, wantMounted)
			}
			if health := Health(st, len(svc.Spec.Adapters)); tt.wantHeld && (health.State != constants.AIMStatusReady ||
				health.Reason != ReasonStaging || !strings.Contains(health.Message, "serving adapters from PVC old-pvc")) {
				t.Errorf("health = %s/%s: %q, want Ready/%s naming old-pvc", health.State, health.Reason, health.Message, ReasonStaging)
			}
			if health := Health(st, len(svc.Spec.Adapters)); tt.wantMessage != "" && !strings.Contains(health.Message, tt.wantMessage) {
				t.Errorf("health message %q does not contain %q", health.Message, tt.wantMessage)
			}
		})
	}
}

// An adapter added while a move is held is staged on the mounted disk as well as
// the new one, and status.adapters describes the mounted disk. When the service
// later falls back to the recorded PVC, the adapter staged only on the new disk
// is not reported Downloaded there and is staged onto it.
func TestHeldMoveStagesAddedAdapterOnMountedDisk(t *testing.T) {
	svc := serviceWithAdapters("lora-a", "lora-b")
	svc.Status.AdapterDiskPersistentVolumeClaim = testOldAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testOldAdapterPVCUID
	svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(serviceWithAdapters("lora-a"), testOldAdapterPVC, testOldAdapterPVCUID)
	svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{statusAdapter("lora-a")}
	artifacts := map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
		"lora-b": adapterArtifact("lora-b", "base"),
	}
	running := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}}
	stagingOn := func(plan controllerutils.PlanResult, pvc, uid string) bool {
		name := StagingJobName(svc, "lora-b", pvc, uid)
		return slices.ContainsFunc(plan.GetToApply(), func(obj client.Object) bool { return obj.GetName() == name })
	}
	stateOf := func(status *aimv1alpha1.AIMServiceStatus, name string) aimv1alpha1.AIMAdapterState {
		for _, ad := range status.Adapters {
			if ad.Name == name {
				return ad.State
			}
		}
		return ""
	}

	// lora-a is still staging on the new disk, so the move stays held.
	deps := depsWith(modelParent(testNewAdapterPVC), artifacts)
	deps.AdapterDiskPVCUID = testNewAdapterPVCUID
	deps = withSyncedSubtree(deps, svc)
	deps.StagingJobs["lora-a"] = controllerutils.FetchResult[*batchv1.Job]{Value: running}
	st := Compose(svc, deps)
	if st.HeldAdapterDiskPVC != testOldAdapterPVC || st.HeldAdapterDiskPVCUID != testOldAdapterPVCUID {
		t.Fatalf("held = %q (%q), want %s (%s)", st.HeldAdapterDiskPVC, st.HeldAdapterDiskPVCUID,
			testOldAdapterPVC, testOldAdapterPVCUID)
	}
	var plan controllerutils.PlanResult
	Plan(&plan, svc, deps, st, nil)
	if !stagingOn(plan, testNewAdapterPVC, testNewAdapterPVCUID) || !stagingOn(plan, testOldAdapterPVC, testOldAdapterPVCUID) {
		t.Errorf("lora-b staged on new disk = %v, on mounted disk = %v; want both",
			stagingOn(plan, testNewAdapterPVC, testNewAdapterPVCUID), stagingOn(plan, testOldAdapterPVC, testOldAdapterPVCUID))
	}

	// lora-b lands on the new disk only; status keeps describing the mounted disk.
	deps.StagingJobs["lora-b"] = controllerutils.FetchResult[*batchv1.Job]{Value: succeededJob("b")}
	st = Compose(svc, deps)
	DecorateStatus(&svc.Status, nil, st)
	if got := stateOf(&svc.Status, "lora-a"); got != aimv1alpha1.AdapterStateDownloaded {
		t.Errorf("lora-a = %q on the mounted disk, want Downloaded", got)
	}
	if got := stateOf(&svc.Status, "lora-b"); got == aimv1alpha1.AdapterStateDownloaded {
		t.Fatalf("lora-b reported Downloaded on the mounted disk, where it was never staged")
	}
	if svc.Status.AdapterDiskPersistentVolumeClaim != testOldAdapterPVC {
		t.Fatalf("recorded adapter disk = %q, want %s while held", svc.Status.AdapterDiskPersistentVolumeClaim, testOldAdapterPVC)
	}

	// The parent stops publishing the new PVC, so the service resolves the recorded one.
	fallback := depsWith(modelParent(""), artifacts)
	fallback.AdapterDiskPVC = testOldAdapterPVC
	fallback.AdapterDiskPVCUID = testOldAdapterPVCUID
	st = Compose(svc, fallback)
	if st.StorageBindingChanged || st.HeldAdapterDiskPVC != "" {
		t.Fatalf("changed = %v, held = %q; want the recorded binding resolved", st.StorageBindingChanged, st.HeldAdapterDiskPVC)
	}
	for _, ad := range st.Adapters {
		if ad.Name == "lora-b" && ad.State == aimv1alpha1.AdapterStateDownloaded {
			t.Fatalf("lora-b reported Downloaded on the recorded disk after the fallback")
		}
	}
	plan = controllerutils.PlanResult{}
	Plan(&plan, svc, fallback, st, nil)
	if !stagingOn(plan, testOldAdapterPVC, testOldAdapterPVCUID) {
		t.Errorf("lora-b not staged onto the recorded disk after the fallback")
	}
}

func TestFetchDetectsRecordedAdapterDiskGone(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("register core API: %v", err)
	}
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatalf("register batch API: %v", err)
	}
	if err := aimv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("register AIM API: %v", err)
	}
	pvc := func(name, uid string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID(uid)}}
	}
	deleting := pvc(testOldAdapterPVC, testOldAdapterPVCUID)
	deleting.Finalizers = []string{"kubernetes.io/pvc-protection"}
	deleting.DeletionTimestamp = &metav1.Time{Time: time.Now()}

	for _, tt := range []struct {
		name     string
		recorded *corev1.PersistentVolumeClaim
		want     bool
	}{
		{name: "recorded disk exists", recorded: pvc(testOldAdapterPVC, testOldAdapterPVCUID)},
		{name: "recorded disk deleted", want: true},
		{name: "recorded disk being deleted", recorded: deleting, want: true},
		{name: "recorded disk recreated", recorded: pvc(testOldAdapterPVC, "recreated-uid"), want: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceWithAdapters("lora-a")
			svc.Status.AdapterDiskPersistentVolumeClaim = testOldAdapterPVC
			svc.Status.AdapterDiskPersistentVolumeClaimUID = testOldAdapterPVCUID
			parent := modelParent(testNewAdapterPVC)
			recordedJob := succeededJob(StagingJobName(svc, "lora-a", testOldAdapterPVC, testOldAdapterPVCUID))
			objects := []client.Object{parent, pvc(testNewAdapterPVC, testNewAdapterPVCUID), recordedJob}
			if tt.recorded != nil {
				objects = append(objects, tt.recorded)
			}
			c := fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()

			deps := Fetch(context.Background(), c, svc, ParentRef{Name: parent.Name})
			if deps.RecordedAdapterDiskGone != tt.want {
				t.Errorf("RecordedAdapterDiskGone = %v, want %v", deps.RecordedAdapterDiskGone, tt.want)
			}
			job, fetched := deps.RecordedStagingJobs["lora-a"]
			if wantFetched := !tt.want; fetched != wantFetched || (fetched && !jobPresent(job)) {
				t.Errorf("recorded-disk staging Job fetched = %v (present %v), want %v", fetched, jobPresent(job), wantFetched)
			}
		})
	}
}

// The staging Jobs of a removed adapter are deleted on both disks of a held move,
// so a re-added adapter is staged again after the subtree sync prunes its files.
func TestPlanDeletesStagingJobsOfRemovedAdapters(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("register core API: %v", err)
	}
	if err := batchv1.AddToScheme(scheme); err != nil {
		t.Fatalf("register batch API: %v", err)
	}
	if err := aimv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("register AIM API: %v", err)
	}
	pvc := func(name, uid string) *corev1.PersistentVolumeClaim {
		return &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID(uid)}}
	}
	svc := serviceWithAdapters("lora-a")
	svc.Status.AdapterDiskPersistentVolumeClaim = testOldAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testOldAdapterPVCUID
	removed := statusAdapter("lora-b")
	removed.State = aimv1alpha1.AdapterStateDeleting
	svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{statusAdapter("lora-a"), removed}
	parent := modelParent(testNewAdapterPVC)
	declaredJob := StagingJobName(svc, "lora-a", testNewAdapterPVC, testNewAdapterPVCUID)
	removedNew := StagingJobName(svc, "lora-b", testNewAdapterPVC, testNewAdapterPVCUID)
	removedOld := StagingJobName(svc, "lora-b", testOldAdapterPVC, testOldAdapterPVCUID)
	c := fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(
		parent,
		pvc(testNewAdapterPVC, testNewAdapterPVCUID),
		pvc(testOldAdapterPVC, testOldAdapterPVCUID),
		succeededJob(declaredJob),
		succeededJob(removedNew),
		succeededJob(removedOld),
	).Build()

	deps := Fetch(context.Background(), c, svc, ParentRef{Name: parent.Name})
	var plan controllerutils.PlanResult
	Plan(&plan, svc, deps, Compose(svc, deps), nil)

	var deleted []string
	for _, obj := range plan.GetToDelete() {
		deleted = append(deleted, obj.GetName())
	}
	slices.Sort(deleted)
	want := []string{removedNew, removedOld}
	slices.Sort(want)
	if !slices.Equal(deleted, want) {
		t.Errorf("deleted = %v, want %v", deleted, want)
	}
}

// A re-added adapter whose previous staging Job is still being deleted waits for
// a fresh Job; an adapter status records as staged stays Downloaded meanwhile.
func TestComposeIgnoresStagingJobBeingDeleted(t *testing.T) {
	for _, tt := range []struct {
		name      string
		recorded  bool
		wantState aimv1alpha1.AIMAdapterState
	}{
		{name: "re-added after its files were pruned", wantState: aimv1alpha1.AdapterStatePending},
		{name: "staged, Job deleted by its TTL", recorded: true, wantState: aimv1alpha1.AdapterStateDownloaded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceWithAdapters("lora-a")
			svc.Status.AdapterDiskPersistentVolumeClaim = testAdapterPVC
			svc.Status.AdapterDiskPersistentVolumeClaimUID = testAdapterPVCUID
			svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(svc, testAdapterPVC, testAdapterPVCUID)
			if tt.recorded {
				svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{statusAdapter("lora-a")}
			}
			deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
				"lora-a": adapterArtifact("lora-a", "base"),
			})
			staging := StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID)
			job := succeededJob(staging)
			job.DeletionTimestamp = &metav1.Time{Time: time.Now()}
			deps.StagingJobs["lora-a"] = controllerutils.FetchResult[*batchv1.Job]{Value: job}

			st := Compose(svc, deps)
			if got := st.Adapters[0].State; got != tt.wantState {
				t.Fatalf("adapter state = %q, want %q", got, tt.wantState)
			}
			var plan controllerutils.PlanResult
			Plan(&plan, svc, deps, st, nil)
			if slices.ContainsFunc(plan.GetToApply(), func(obj client.Object) bool { return obj.GetName() == staging }) {
				t.Error("staging Job planned while the previous one is being deleted")
			}
		})
	}
}

func TestBuildStagingJobContract(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	artifact := adapterArtifact("lora-a", "base")
	ad := Observation{
		Name: "lora-a", AdapterPath: "lora-a", ModelID: "org/adapter",
		BaseModelID: "org/base", SourceURI: "hf://org/lora-a",
	}

	job := BuildStagingJob(svc, artifact, testAdapterPVC, testAdapterPVCUID, ad, nil)
	container := job.Spec.Template.Spec.Containers[0]

	if container.Command[0] != "/adapter-stage.sh" {
		t.Errorf("command = %v, want /adapter-stage.sh", container.Command)
	}
	if len(container.Args) != 1 || container.Args[0] != "hf://org/lora-a" {
		t.Errorf("args = %v, want [hf://org/lora-a]", container.Args)
	}
	env := map[string]string{}
	for _, e := range container.Env {
		env[e.Name] = e.Value
	}
	if env["SERVICE_ID"] != string(svc.UID) {
		t.Errorf("SERVICE_ID = %q, want %q", env["SERVICE_ID"], svc.UID)
	}
	if env["ADAPTER_PATH"] != "lora-a" {
		t.Errorf("ADAPTER_PATH = %q, want lora-a", env["ADAPTER_PATH"])
	}
	if env["ADAPTER_BASE_MODEL_ID"] != "org/base" {
		t.Errorf("ADAPTER_BASE_MODEL_ID = %q, want org/base", env["ADAPTER_BASE_MODEL_ID"])
	}
	if env["ADAPTER_PVC_ROOT"] != constants.AIMAdapterPVCRoot {
		t.Errorf("ADAPTER_PVC_ROOT = %q, want %q", env["ADAPTER_PVC_ROOT"], constants.AIMAdapterPVCRoot)
	}
	// Non-root HF/XET clients need a writable cache dir; without these the XET
	// backend fails with "Permission denied" against $HOME/.cache.
	if env["HF_HOME"] != "/tmp/.hf" {
		t.Errorf("HF_HOME = %q, want /tmp/.hf", env["HF_HOME"])
	}
	if env["TMPDIR"] != "/tmp/" {
		t.Errorf("TMPDIR = %q, want /tmp/", env["TMPDIR"])
	}
	if job.Spec.Template.Spec.Volumes[0].PersistentVolumeClaim.ClaimName != testAdapterPVC {
		t.Error("staging job must mount the adapter disk PVC")
	}
}

func TestBuildStagingJobUsesTypedAdapterS3Connection(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	artifact := adapterArtifact("lora-a", "base")
	artifact.Spec.SourceURI = "s3://adapter-bucket/lora-a"
	artifact.Spec.ModelDownloadImage = "example.invalid/custom-downloader:latest"
	artifact.Spec.Env = []corev1.EnvVar{
		{Name: "AWS_ENDPOINT_URL", Value: "https://artifact.example"},
		{Name: "AWS_ACCESS_KEY_ID", Value: "artifact-access"},
		{Name: "HTTPS_PROXY", Value: "http://artifact-proxy:8080"},
		{Name: "AWS_PROFILE", Value: "artifact-profile"},
		{Name: "PYTHONPATH", Value: "/artifact/code"},
		{Name: "AIM_S3_LOG_LEVEL", Value: "DEBUG"},
	}
	ad := Observation{
		Name:        "lora-a",
		AdapterPath: "lora-a",
		ModelID:     "org/base",
		SourceURI:   artifact.Spec.SourceURI,
	}
	config := &aimv1alpha1.AIMRuntimeConfigCommon{
		Caching: &aimv1alpha1.AIMRuntimeConfigCachingConfig{
			Env: []corev1.EnvVar{
				{Name: "HTTPS_PROXY", Value: "http://admin-proxy:8080"},
				{Name: "AWS_PROFILE", Value: "admin-profile"},
			},
		},
		AdditionalCABundleRef: &aimv1alpha1.AdditionalCABundleReference{
			Name: "company-ca",
			Key:  "ca.crt",
		},
		Artifact: &aimv1alpha1.AIMArtifactConfig{
			S3: &aimv1alpha1.S3ConnectionConfig{
				Endpoint: "https://s3.internal.example",
				Auth: &aimv1alpha1.S3AuthConfig{
					Mode: aimv1alpha1.S3AuthModeStatic,
					CredentialsSecretRef: &aimv1alpha1.S3CredentialsSecretReference{
						Name: "adapter-s3-credentials",
					},
				},
				TLS: &aimv1alpha1.S3TLSConfig{
					CABundleRef: &aimv1alpha1.S3CABundleReference{
						Kind: "Secret",
						Name: "adapter-s3-ca",
						Key:  "ca.crt",
					},
				},
			},
		},
	}

	job := BuildStagingJob(svc, artifact, testAdapterPVC, testAdapterPVCUID, ad, config, true)
	container := job.Spec.Template.Spec.Containers[0]
	env := envMap(container.Env)

	if container.Image != aimv1alpha1.DefaultDownloadImage {
		t.Errorf(
			"image = %q, want release-coupled downloader %q",
			container.Image,
			aimv1alpha1.DefaultDownloadImage,
		)
	}
	if env["AWS_ENDPOINT_URL"] != "https://s3.internal.example" {
		t.Errorf("AWS_ENDPOINT_URL = %q, want typed endpoint", env["AWS_ENDPOINT_URL"])
	}
	if env["AWS_ACCESS_KEY_ID"] != "" ||
		env["AWS_ACCESS_KEY_ID_FILE"] == "" {
		t.Error("typed credentials must replace artifact credential values with mounted files")
	}
	if env["AWS_CA_BUNDLE"] != "/etc/aim/trust/ca-bundle.crt" {
		t.Errorf("AWS_CA_BUNDLE = %q, want mounted CA path", env["AWS_CA_BUNDLE"])
	}
	if env["HTTPS_PROXY"] != "http://admin-proxy:8080" {
		t.Errorf("HTTPS_PROXY = %q, want administrator runtime config caching proxy", env["HTTPS_PROXY"])
	}
	if env["AWS_PROFILE"] != "admin-profile" {
		t.Errorf("AWS_PROFILE = %q, want administrator runtime config caching profile", env["AWS_PROFILE"])
	}
	if env["AIM_S3_LOG_LEVEL"] != "DEBUG" {
		t.Errorf("AIM_S3_LOG_LEVEL = %q, want safe artifact tuning", env["AIM_S3_LOG_LEVEL"])
	}
	if _, ok := env["PYTHONPATH"]; ok {
		t.Error("artifact PYTHONPATH survived typed S3 filtering")
	}
	if len(job.Spec.Template.Spec.Volumes) != 5 {
		t.Fatalf("volumes = %d, want adapter disk, credentials, two CA inputs, and combined CA output", len(job.Spec.Template.Spec.Volumes))
	}
	if len(job.Spec.Template.Spec.InitContainers) != 1 ||
		len(job.Spec.Template.Spec.InitContainers[0].Args) != 3 {
		t.Fatalf("combined trust init = %#v", job.Spec.Template.Spec.InitContainers)
	}
	if got := job.Spec.Template.Spec.InitContainers[0].Env; len(got) != 0 {
		t.Errorf("trust init env = %#v, want no rollout metadata", got)
	}
}

func TestRuntimeConfigForAdapterStagingUsesAdapterS3TrustBoundary(t *testing.T) {
	serviceConfig := &aimv1alpha1.AIMRuntimeConfigCommon{
		Caching: &aimv1alpha1.AIMRuntimeConfigCachingConfig{
			Env: []corev1.EnvVar{
				{Name: "SERVICE_ENV", Value: "preserved"},
				{Name: "SERVICE_ONLY", Value: "kept"},
			},
		},
		Artifact: &aimv1alpha1.AIMArtifactConfig{
			ModelDownloadImage: "service-image",
			S3: &aimv1alpha1.S3ConnectionConfig{
				Endpoint: "https://service-s3.example",
			},
		},
	}
	adapterConfig := &aimv1alpha1.AIMRuntimeConfigCommon{
		Caching: &aimv1alpha1.AIMRuntimeConfigCachingConfig{
			Env: []corev1.EnvVar{
				{Name: "SERVICE_ENV", Value: "adapter-wins"},
				{Name: "HTTPS_PROXY", Value: "http://adapter-proxy:8080"},
			},
		},
		Artifact: &aimv1alpha1.AIMArtifactConfig{
			S3: &aimv1alpha1.S3ConnectionConfig{
				Endpoint: "https://adapter-s3.example",
			},
		},
	}

	got := runtimeConfigForAdapterStaging(serviceConfig, adapterConfig)
	if got.Artifact == nil || got.Artifact.S3 == nil {
		t.Fatal("expected adapter S3 connection")
	}
	if got.Artifact.S3.Endpoint != "https://adapter-s3.example" {
		t.Errorf("endpoint = %q, want adapter endpoint", got.Artifact.S3.Endpoint)
	}
	if got.Artifact.ModelDownloadImage != "service-image" {
		t.Errorf("modelDownloadImage = %q, want service setting", got.Artifact.ModelDownloadImage)
	}
	cachingEnv := envMap(aimruntimeconfig.CachingEnv(got))
	if cachingEnv["SERVICE_ENV"] != "adapter-wins" {
		t.Error("adapter runtime config caching env did not take precedence")
	}
	if cachingEnv["HTTPS_PROXY"] != "http://adapter-proxy:8080" {
		t.Error("adapter runtime config caching proxy was not preserved")
	}
	if cachingEnv["SERVICE_ONLY"] != "kept" {
		t.Error("service runtime config caching env was dropped")
	}
	if serviceConfig.Artifact.S3.Endpoint != "https://service-s3.example" {
		t.Error("service runtime config was mutated")
	}
	if envMap(serviceConfig.Caching.Env)["SERVICE_ENV"] != "preserved" {
		t.Error("service runtime config caching env was mutated")
	}
}

func TestAddVolumeMountReadOnlySubPath(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	isvc := isvcWithContainer()
	AddVolumeMount(isvc, svc, testAdapterPVC, 64)

	if len(isvc.Spec.Predictor.Volumes) != 1 {
		t.Fatalf("expected one adapter volume, got %d", len(isvc.Spec.Predictor.Volumes))
	}
	vol := isvc.Spec.Predictor.Volumes[0]
	if vol.PersistentVolumeClaim == nil || !vol.PersistentVolumeClaim.ReadOnly {
		t.Error("adapter volume must be read-only")
	}
	mounts := isvc.Spec.Predictor.Model.VolumeMounts
	if len(mounts) != 1 {
		t.Fatalf("expected one mount, got %d", len(mounts))
	}
	m := mounts[0]
	if m.MountPath != constants.AIMAdapterMountPath {
		t.Errorf("mount path = %q, want %q", m.MountPath, constants.AIMAdapterMountPath)
	}
	if m.SubPath != string(svc.UID) {
		t.Errorf("subPath = %q, want service UID %q", m.SubPath, svc.UID)
	}
	if !m.ReadOnly {
		t.Error("adapter mount must be read-only")
	}

	// Default (static) service emits the source/mode/cap envs but no refresh interval.
	env := envMap(isvc.Spec.Predictor.Model.Env)
	if env[constants.EnvAIMAdapterSource] != constants.AIMAdapterMountPath {
		t.Errorf("AIM_ADAPTER_SOURCE = %q, want %q", env[constants.EnvAIMAdapterSource], constants.AIMAdapterMountPath)
	}
	if env[constants.EnvAIMAdapterMode] != string(aimv1alpha1.AdapterModeStatic) {
		t.Errorf("AIM_ADAPTER_MODE = %q, want %q (default static)", env[constants.EnvAIMAdapterMode], aimv1alpha1.AdapterModeStatic)
	}
	if env[constants.EnvAIMAdapterMaxCount] != "8" || env[constants.EnvAIMAdapterMaxCPUCount] != "16" || env[constants.EnvAIMAdapterMaxRank] != "64" {
		t.Errorf("unexpected MAX_* caps: count=%q cpu=%q rank=%q", env[constants.EnvAIMAdapterMaxCount], env[constants.EnvAIMAdapterMaxCPUCount], env[constants.EnvAIMAdapterMaxRank])
	}
	if _, ok := env[constants.EnvAIMAdapterRefreshInterval]; ok {
		t.Error("static mode must not set AIM_ADAPTER_REFRESH_INTERVAL")
	}
}

func TestAddVolumeMountDynamicSetsRefreshInterval(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
	isvc := isvcWithContainer()
	AddVolumeMount(isvc, svc, testAdapterPVC, constants.DefaultAIMAdapterMaxRank)

	env := envMap(isvc.Spec.Predictor.Model.Env)
	if env[constants.EnvAIMAdapterMode] != string(aimv1alpha1.AdapterModeDynamic) {
		t.Errorf("AIM_ADAPTER_MODE = %q, want dynamic", env[constants.EnvAIMAdapterMode])
	}
	if env[constants.EnvAIMAdapterRefreshInterval] != "30" {
		t.Errorf("AIM_ADAPTER_REFRESH_INTERVAL = %q, want 30", env[constants.EnvAIMAdapterRefreshInterval])
	}
}

func TestDecorateStatusReportsResolvedRank(t *testing.T) {
	status := &aimv1alpha1.AIMServiceStatus{AdapterMaxRank: 32}

	DecorateStatus(status, nil, State{MaxRank: 64})
	if status.AdapterMaxRank != 64 {
		t.Errorf("status.AdapterMaxRank = %d, want resolved 64", status.AdapterMaxRank)
	}
}

func envMap(envs []corev1.EnvVar) map[string]string {
	m := make(map[string]string, len(envs))
	for _, e := range envs {
		m[e.Name] = e.Value
	}
	return m
}

func TestIsActive(t *testing.T) {
	if IsActive(serviceWithAdapters()) {
		t.Error("no mode, no spec adapters and no status adapters must be inactive")
	}
	if !IsActive(serviceWithAdapters("a")) {
		t.Error("declared adapters must keep the engine active")
	}
	svc := serviceWithAdapters() // empty spec
	svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{statusAdapter("a")}
	if !IsActive(svc) {
		t.Error("status-carried adapters (pending removal) must keep the engine active")
	}

	// Dynamic mode keeps the engine active even with zero adapters, so the subtree
	// is provisioned and the disk mounted at zero (add/remove never restarts).
	dynEmpty := serviceWithAdapters()
	dynEmpty.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
	if !dynEmpty.Spec.AdaptersEnabled() {
		t.Error("dynamic mode must report AdaptersEnabled at zero adapters")
	}
	if !IsActive(dynEmpty) {
		t.Error("dynamic mode must keep the engine active at zero adapters")
	}

	// Static (the default) with no adapters needs no disk: nothing to mount.
	staticEmpty := serviceWithAdapters()
	staticEmpty.Spec.AdapterMode = aimv1alpha1.AdapterModeStatic
	if staticEmpty.Spec.AdaptersEnabled() {
		t.Error("static mode with no adapters must not report AdaptersEnabled")
	}
	if IsActive(staticEmpty) {
		t.Error("static mode with no adapters must be inactive")
	}
}

// An adapter-mode service with zero adapters still provisions its subtree (so the
// read-only subPath mount binds) and, once synced, is mountable and stable — the
// whole point of decoupling the mount from the list length.
func TestComposeAdapterModeEmptyProvisionsSubtree(t *testing.T) {
	svc := serviceWithAdapters() // empty spec
	svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
	deps := depsWith(modelParent(testAdapterPVC), nil)

	// Before the first sync: disk resolved but subtree not yet ready, so a
	// (non-empty) desired key drives a subtree-sync Job and the ISVC waits.
	st := Compose(svc, deps)
	if st.ConfigErr != nil {
		t.Fatalf("unexpected config error: %v", st.ConfigErr)
	}
	if st.DesiredKey == "" {
		t.Error("empty-set desired key must be non-empty so the first sync runs")
	}
	if st.SubtreeReady || st.Ready {
		t.Error("subtree must not be ready before the first sync succeeds")
	}
	if st.MaxRank != constants.DefaultAIMAdapterMaxRank {
		t.Errorf("dynamic empty service MaxRank = %d, want default %d", st.MaxRank, constants.DefaultAIMAdapterMaxRank)
	}
	var plan controllerutils.PlanResult
	Plan(&plan, svc, deps, st, nil)
	sawSync := false
	for _, obj := range plan.GetToApply() {
		if job, ok := obj.(*batchv1.Job); ok && job.Name == SubtreeSyncJobName(svc, testAdapterPVC, testAdapterPVCUID) {
			sawSync = true
		}
	}
	if !sawSync {
		t.Error("Plan must emit a subtree-sync Job to mkdir the subtree at zero adapters")
	}

	// After the sync succeeds the subtree is mountable and the mount is added.
	st = Compose(svc, withSyncedSubtree(deps, svc))
	if !st.SubtreeReady || !st.Ready {
		t.Errorf("subtree must be mountable after sync (SubtreeReady=%v Ready=%v)", st.SubtreeReady, st.Ready)
	}
	isvc := isvcWithContainer()
	AddVolumeMount(isvc, svc, st.AdapterDiskPVC, st.MaxRank)
	if len(isvc.Spec.Predictor.Model.VolumeMounts) != 1 {
		t.Error("adapter disk must be mounted even with zero adapters declared")
	}
}

// Removing an adapter keeps it visible as Deleting until the prune sync lands, so
// the removal is observable in status.adapters.
func TestComposeMarksRemovedAdapterDeleting(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{
		statusAdapter("lora-a"),
		statusAdapter("lora-b"),
	}
	// Status key still reflects the two-adapter set => prune not yet confirmed.
	svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(
		serviceWithAdapters("lora-a", "lora-b"), testAdapterPVC, testAdapterPVCUID)
	svc.Status.AdapterDiskPersistentVolumeClaim = testAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testAdapterPVCUID
	deps := depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
	})

	st := Compose(svc, deps)

	byName := map[string]Observation{}
	for _, ad := range st.Adapters {
		byName[ad.Name] = ad
	}
	if _, ok := byName["lora-a"]; !ok {
		t.Error("declared adapter lora-a must remain present")
	}
	b, ok := byName["lora-b"]
	if !ok || b.State != aimv1alpha1.AdapterStateDeleting {
		t.Errorf("removed adapter lora-b must be marked Deleting, got %+v (ok=%v)", b, ok)
	}
	// A removal in progress must not flip AllStaged false for the kept set.
	if st.ConfigErr != nil {
		t.Errorf("removal must not be a config error: %v", st.ConfigErr)
	}
}

// Once the prune sync for the reduced set succeeds, the removed adapter is
// dropped from status and the new synced key is recorded.
func TestComposeDropsRemovedAdapterAfterPrune(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{
		statusAdapter("lora-a"),
		statusAdapter("lora-b"),
	}
	svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(
		serviceWithAdapters("lora-a", "lora-b"), testAdapterPVC, testAdapterPVCUID)
	svc.Status.AdapterDiskPersistentVolumeClaim = testAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testAdapterPVCUID
	deps := withSyncedSubtree(
		depsWith(modelParent(testAdapterPVC), map[string]*aimv1alpha1.AIMArtifact{
			"lora-a": adapterArtifact("lora-a", "base"),
		}),
		svc,
	)

	st := Compose(svc, deps)

	for _, ad := range st.Adapters {
		if ad.Name == "lora-b" {
			t.Errorf("removed adapter lora-b must be dropped once its prune sync succeeded, got %+v", ad)
		}
	}

	status := &aimv1alpha1.AIMServiceStatus{}
	DecorateStatus(status, nil, st)
	if len(status.Adapters) != 1 || status.Adapters[0].Name != "lora-a" {
		t.Errorf("status must list only lora-a after prune, got %+v", status.Adapters)
	}
	if status.AdapterSubtreeSyncKey != desiredAdapterKey(svc, testAdapterPVC, testAdapterPVCUID) {
		t.Errorf("synced key = %q, want one-adapter key %q", status.AdapterSubtreeSyncKey, desiredAdapterKey(svc, testAdapterPVC, testAdapterPVCUID))
	}
}

// Dropping the LAST adapter: the engine stays active (status carries Deleting),
// plans the empty-set prune sync (but no staging), then clears status once pruned.
func TestComposeDropToZeroDeletingThenPruned(t *testing.T) {
	svc := serviceWithAdapters() // empty spec
	svc.Spec.AdapterMode = aimv1alpha1.AdapterModeDynamic
	svc.Status.Adapters = []aimv1alpha1.AIMServiceAdapterStatus{
		statusAdapter("lora-a"),
	}
	svc.Status.AdapterSubtreeSyncKey = desiredAdapterKey(
		serviceWithAdapters("lora-a"), testAdapterPVC, testAdapterPVCUID)
	svc.Status.AdapterDiskPersistentVolumeClaim = testAdapterPVC
	svc.Status.AdapterDiskPersistentVolumeClaimUID = testAdapterPVCUID
	deps := depsWith(modelParent(testAdapterPVC), nil)

	// Before prune: lora-a shown Deleting; an empty-set prune sync is planned and
	// no staging job is created for the adapter being removed.
	st := Compose(svc, deps)
	if len(st.Adapters) != 1 || st.Adapters[0].State != aimv1alpha1.AdapterStateDeleting {
		t.Fatalf("expected lora-a Deleting while dropping to zero, got %+v", st.Adapters)
	}
	var plan controllerutils.PlanResult
	Plan(&plan, svc, deps, st, nil)
	var sawSync, sawStage bool
	for _, obj := range plan.GetToApply() {
		job, ok := obj.(*batchv1.Job)
		if !ok {
			continue
		}
		switch job.Name {
		case SubtreeSyncJobName(svc, testAdapterPVC, testAdapterPVCUID):
			sawSync = true
		case StagingJobName(svc, "lora-a", testAdapterPVC, testAdapterPVCUID):
			sawStage = true
		}
	}
	if !sawSync {
		t.Error("Plan must emit the empty-set subtree-sync job to prune the last adapter")
	}
	if sawStage {
		t.Error("Plan must not stage an adapter that is being deleted")
	}

	// After the prune succeeds: adapter status is cleared, but the subtree stays
	// mountable (Dynamic mode keeps the mount even at zero adapters). The synced
	// key advances to the empty-set key — a non-empty, stable value — rather than
	// "" (never-synced), so the sync Job does not re-run forever.
	deps = withSyncedSubtree(deps, svc)
	st = Compose(svc, deps)
	if len(st.Adapters) != 0 {
		t.Errorf("expected no adapters after the final prune, got %+v", st.Adapters)
	}
	if !st.SubtreeReady {
		t.Error("subtree must stay mountable at zero adapters in Dynamic mode")
	}
	status := &aimv1alpha1.AIMServiceStatus{}
	DecorateStatus(status, nil, st)
	if len(status.Adapters) != 0 {
		t.Errorf("status adapters must be empty after drop-to-zero prune, got %+v", status.Adapters)
	}
	emptyKey := desiredAdapterKey(svc, testAdapterPVC, testAdapterPVCUID)
	if emptyKey == "" {
		t.Fatal("empty-set key must be non-empty to disambiguate from never-synced")
	}
	if status.AdapterSubtreeSyncKey != emptyKey {
		t.Errorf("synced key must advance to the empty-set key %q, got %q", emptyKey, status.AdapterSubtreeSyncKey)
	}
}

// A transient parent-resolution gap (the parent's status carries no adapter PVC
// this cycle) must not blank the mount: Compose falls back to the PVC last
// persisted on the service status.
func TestComposeStickyAdapterDiskPVC(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Status.AdapterDiskPersistentVolumeClaim = "sticky-pvc"
	svc.Status.AdapterDiskPersistentVolumeClaimUID = "sticky-uid"
	deps := depsWith(modelParent(""), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
	})

	st := Compose(svc, deps)
	if st.AdapterDiskPVC != "sticky-pvc" {
		t.Errorf("AdapterDiskPVC = %q, want sticky fallback sticky-pvc", st.AdapterDiskPVC)
	}
	if st.AdapterDiskPVCUID != "sticky-uid" {
		t.Errorf("AdapterDiskPVCUID = %q, want sticky fallback sticky-uid", st.AdapterDiskPVCUID)
	}
}

// The freshly resolved parent PVC always wins over the sticky status value.
func TestComposeFreshPVCWinsOverSticky(t *testing.T) {
	svc := serviceWithAdapters("lora-a")
	svc.Status.AdapterDiskPersistentVolumeClaim = "stale-pvc"
	svc.Status.AdapterDiskPersistentVolumeClaimUID = "stale-uid"
	deps := depsWith(modelParent("fresh-pvc"), map[string]*aimv1alpha1.AIMArtifact{
		"lora-a": adapterArtifact("lora-a", "base"),
	})

	st := Compose(svc, deps)
	if st.AdapterDiskPVC != "fresh-pvc" {
		t.Errorf("AdapterDiskPVC = %q, want freshly resolved fresh-pvc", st.AdapterDiskPVC)
	}
}

// DecorateStatus advances the persisted binding only once it is switchable and
// never clears the previous mountable generation on a transient gap.
func TestDecorateStatusPersistsAdapterDiskPVC(t *testing.T) {
	status := &aimv1alpha1.AIMServiceStatus{}
	DecorateStatus(status, nil, State{
		AdapterDiskPVC:    "pvc-1",
		AdapterDiskPVCUID: "uid-1",
		DesiredKey:        "key-1",
		BindingSwitchable: true,
	})
	if status.AdapterDiskPersistentVolumeClaim != "pvc-1" {
		t.Errorf("AdapterDiskPersistentVolumeClaim = %q, want pvc-1", status.AdapterDiskPersistentVolumeClaim)
	}
	if status.AdapterDiskPersistentVolumeClaimUID != "uid-1" {
		t.Errorf("AdapterDiskPersistentVolumeClaimUID = %q, want uid-1",
			status.AdapterDiskPersistentVolumeClaimUID)
	}

	// A replacement that is not switchable must not advance or clear the binding.
	DecorateStatus(status, nil, State{AdapterDiskPVC: "pvc-2", AdapterDiskPVCUID: "uid-2"})
	if status.AdapterDiskPersistentVolumeClaim != "pvc-1" {
		t.Errorf("sticky PVC must not be cleared on an empty cycle, got %q", status.AdapterDiskPersistentVolumeClaim)
	}
	if status.AdapterDiskPersistentVolumeClaimUID != "uid-1" {
		t.Errorf("sticky PVC UID must remain uid-1, got %q", status.AdapterDiskPersistentVolumeClaimUID)
	}
}

// PreserveExistingMount reports when the adapter wiring can't be resolved this
// cycle, so callers skip re-applying an ISVC that would drop the mount.
func TestPreserveExistingMount(t *testing.T) {
	tests := []struct {
		name       string
		mode       aimv1alpha1.AIMAdapterMode
		adapters   []string
		pvc        string
		pvcUID     string
		changed    bool
		switchable bool
		held       string
		want       bool
	}{
		{name: "enabled but PVC unresolved", adapters: []string{"a"}, pvc: "", want: true},
		{name: "enabled but PVC UID unresolved", adapters: []string{"a"}, pvc: "pvc", want: true},
		{name: "enabled and PVC resolved", adapters: []string{"a"}, pvc: "pvc", pvcUID: "uid", want: false},
		{name: "replacement not switchable", adapters: []string{"a"}, pvc: "pvc", pvcUID: "new", changed: true, want: true},
		{name: "replacement switchable", adapters: []string{"a"}, pvc: "pvc", pvcUID: "new", changed: true, switchable: true, want: false},
		{name: "replacement held on the recorded disk", adapters: []string{"a"}, pvc: "pvc", pvcUID: "new", changed: true, held: testOldAdapterPVC, want: false},
		{name: "not enabled (static, no adapters)", adapters: nil, pvc: "", want: false},
		{name: "dynamic at zero adapters, PVC unresolved", mode: aimv1alpha1.AdapterModeDynamic, adapters: nil, pvc: "", want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceWithAdapters(tt.adapters...)
			if tt.mode != "" {
				svc.Spec.AdapterMode = tt.mode
			}
			state := State{
				AdapterDiskPVC:        tt.pvc,
				AdapterDiskPVCUID:     tt.pvcUID,
				StorageBindingChanged: tt.changed,
				BindingSwitchable:     tt.switchable,
				HeldAdapterDiskPVC:    tt.held,
			}
			if got := PreserveExistingMount(svc, state); got != tt.want {
				t.Errorf("PreserveExistingMount() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDecorateStatusMirrorsObservations(t *testing.T) {
	st := State{
		Adapters: []Observation{
			{Name: "a", AdapterPath: "a", ModelID: "org/base", State: aimv1alpha1.AdapterStateDownloaded},
			{Name: "b", AdapterPath: "b", State: aimv1alpha1.AdapterStatePending, LastError: ReasonNotFound},
		},
	}
	status := &aimv1alpha1.AIMServiceStatus{}
	DecorateStatus(status, nil, st)

	if len(status.Adapters) != 2 {
		t.Fatalf("expected 2 status adapters, got %d", len(status.Adapters))
	}
	if status.Adapters[0].State != aimv1alpha1.AdapterStateDownloaded {
		t.Errorf("adapter a state = %q, want Downloaded", status.Adapters[0].State)
	}
	if status.Adapters[1].LastError != ReasonNotFound {
		t.Errorf("adapter b lastError = %q, want %s", status.Adapters[1].LastError, ReasonNotFound)
	}
}

func TestAdapterJobsPassRestrictedPodSecurity(t *testing.T) {
	// The CA bundle adds the trust init container to the staging Job.
	config := &aimv1alpha1.AIMRuntimeConfigCommon{
		AdditionalCABundleRef: &aimv1alpha1.AdditionalCABundleReference{Name: "company-ca", Key: "ca.crt"},
	}
	ad := Observation{
		Name: "lora-a", AdapterPath: "lora-a", ModelID: "org/adapter",
		BaseModelID: "org/base", SourceURI: "hf://org/lora-a",
	}
	svc := serviceWithAdapters("lora-a")

	for name, job := range map[string]*batchv1.Job{
		"staging":      BuildStagingJob(svc, adapterArtifact("lora-a", "base"), testAdapterPVC, testAdapterPVCUID, ad, config, true),
		"subtree-sync": BuildSubtreeSyncJob(svc, modelParent(testAdapterPVC), testAdapterPVC, testAdapterPVCUID, config),
	} {
		if violations := testutil.RestrictedPodSecurityViolations(t, job.Spec.Template.Spec); len(violations) > 0 {
			t.Errorf("%s Job breaks Pod Security restricted: %q", name, violations)
		}
	}
}

func TestAdapterJobsUseInferenceTolerations(t *testing.T) {
	runtimeToleration := corev1.Toleration{Key: "amd.com/gpu", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}
	serviceToleration := corev1.Toleration{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "inference", Effect: corev1.TaintEffectNoSchedule}
	config := &aimv1alpha1.AIMRuntimeConfigCommon{}
	config.Tolerations = []corev1.Toleration{runtimeToleration}
	ad := Observation{
		Name: "lora-a", AdapterPath: "lora-a", ModelID: "org/adapter",
		BaseModelID: "org/base", SourceURI: "hf://org/lora-a",
	}

	tests := []struct {
		name               string
		serviceTolerations []corev1.Toleration
		want               corev1.Toleration
	}{
		{name: "runtime config", want: runtimeToleration},
		{name: "service list replaces runtime config", serviceTolerations: []corev1.Toleration{serviceToleration}, want: serviceToleration},
	}
	for _, tt := range tests {
		svc := serviceWithAdapters("lora-a")
		svc.Spec.Tolerations = tt.serviceTolerations
		for name, job := range map[string]*batchv1.Job{
			"staging":      BuildStagingJob(svc, adapterArtifact("lora-a", "base"), testAdapterPVC, testAdapterPVCUID, ad, config),
			"subtree-sync": BuildSubtreeSyncJob(svc, modelParent(testAdapterPVC), testAdapterPVC, testAdapterPVCUID, config),
		} {
			got := job.Spec.Template.Spec.Tolerations
			if len(got) != 1 || got[0] != tt.want {
				t.Errorf("%s: %s Job tolerations = %v, want [%v]", tt.name, name, got, tt.want)
			}
		}
	}
}

func TestAdapterJobsReadOnlyRuntimeConfigCachingEnv(t *testing.T) {
	config := &aimv1alpha1.AIMRuntimeConfigCommon{
		AIMServiceRuntimeConfig: aimv1alpha1.AIMServiceRuntimeConfig{
			Env: []corev1.EnvVar{{Name: "INFERENCE_ONLY", Value: "1"}},
		},
		Caching: &aimv1alpha1.AIMRuntimeConfigCachingConfig{
			Env: []corev1.EnvVar{{Name: "HTTPS_PROXY", Value: "http://download-proxy:3128"}},
		},
	}
	ad := Observation{
		Name: "lora-a", AdapterPath: "lora-a", ModelID: "org/adapter",
		BaseModelID: "org/base", SourceURI: "hf://org/lora-a",
	}
	svc := serviceWithAdapters("lora-a")

	for name, job := range map[string]*batchv1.Job{
		"staging":      BuildStagingJob(svc, adapterArtifact("lora-a", "base"), testAdapterPVC, testAdapterPVCUID, ad, config),
		"subtree-sync": BuildSubtreeSyncJob(svc, modelParent(testAdapterPVC), testAdapterPVC, testAdapterPVCUID, config),
	} {
		env := envMap(job.Spec.Template.Spec.Containers[0].Env)
		if env["HTTPS_PROXY"] != "http://download-proxy:3128" {
			t.Errorf("%s Job HTTPS_PROXY = %q, want the runtime config spec.caching.env value", name, env["HTTPS_PROXY"])
		}
		if _, set := env["INFERENCE_ONLY"]; set {
			t.Errorf("%s Job has INFERENCE_ONLY from the runtime config spec.env", name)
		}
	}
}
