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

package sideload_test

import (
	"context"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/sideload"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimartifact"
)

// TestBuildCachePvcMatchesController runs the AIMArtifact controller's
// reconcile pipeline for a Ready artifact and checks that the cache PVC it
// creates is the one the CLI builds. A difference would make the controller's
// apply conflict with, or try to shrink, a sideloaded PVC.
func TestBuildCachePvcMatchesController(t *testing.T) {
	ctx := context.Background()
	scheme, err := kube.NewScheme()
	if err != nil {
		t.Fatal(err)
	}

	runtimeConfig := &aimv1alpha1.AIMRuntimeConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "models"},
		Spec: aimv1alpha1.AIMRuntimeConfigSpec{AIMRuntimeConfigCommon: aimv1alpha1.AIMRuntimeConfigCommon{
			AIMServiceRuntimeConfig: aimv1alpha1.AIMServiceRuntimeConfig{
				Storage: &aimv1alpha1.AIMStorageConfig{
					DefaultStorageClassName: ptr.To("longhorn"),
					PVCHeadroomPercent:      ptr.To(int32(20)),
				},
			},
			LabelPropagation: &aimv1alpha1.AIMRuntimeConfigLabelPropagationSpec{
				Enabled: true,
				Match:   []string{"org.example/*"},
			},
		}},
	}
	metadata := metav1.ObjectMeta{
		Name:      "qwen3-0-6b",
		Namespace: "models",
		UID:       "80623919-a858-4e1d-8116-e6353800f07a",
		Labels: map[string]string{
			constants.AimLabelDomain + "/team": "inference",
			"org.example/owner":                "ml-platform",
			"unpropagated":                     "yes",
		},
	}
	spec := aimv1alpha1.AIMArtifactSpec{
		SourceURI:      "hf://Qwen/Qwen3-0.6B",
		Size:           resource.MustParse("1536Mi"),
		DownloadFilter: &aimv1alpha1.AIMDownloadFilter{},
	}
	controllerArtifact := &aimv1alpha1.AIMArtifact{
		ObjectMeta: metadata,
		Spec:       spec,
		Status:     aimv1alpha1.AIMArtifactStatus{Status: constants.AIMStatusReady},
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(runtimeConfig, controllerArtifact, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "models"}}).
		WithStatusSubresource(&aimv1alpha1.AIMArtifact{}).
		Build()

	cliArtifact := &aimv1alpha2.AIMArtifact{ObjectMeta: *metadata.DeepCopy(), Spec: *spec.DeepCopy()}
	mergedConfig, err := sideload.FetchRuntimeConfig(ctx, c, cliArtifact)
	if err != nil {
		t.Fatal(err)
	}
	cliPvc, err := sideload.BuildCachePvc(cliArtifact, mergedConfig, scheme)
	if err != nil {
		t.Fatal(err)
	}

	controllerPvc := reconcileCachePvc(ctx, t, c, controllerArtifact)

	if cliPvc.Name != controllerPvc.Name {
		t.Errorf("name = %q, controller uses %q", cliPvc.Name, controllerPvc.Name)
	}
	if !reflect.DeepEqual(cliPvc.Labels, controllerPvc.Labels) {
		t.Errorf("labels = %v, controller sets %v", cliPvc.Labels, controllerPvc.Labels)
	}
	if !reflect.DeepEqual(cliPvc.OwnerReferences, controllerPvc.OwnerReferences) {
		t.Errorf("owner references = %+v, controller sets %+v", cliPvc.OwnerReferences, controllerPvc.OwnerReferences)
	}
	if !equality.Semantic.DeepEqual(cliPvc.Spec, controllerPvc.Spec) {
		t.Errorf("spec = %+v, controller sets %+v", cliPvc.Spec, controllerPvc.Spec)
	}
}

func reconcileCachePvc(
	ctx context.Context,
	t *testing.T,
	c client.Client,
	artifact *aimv1alpha1.AIMArtifact,
) *corev1.PersistentVolumeClaim {
	t.Helper()
	pipeline := controllerutils.Pipeline[
		*aimv1alpha1.AIMArtifact,
		*aimv1alpha1.AIMArtifactStatus,
		aimartifact.ArtifactFetchResult,
		aimartifact.ArtifactObservation,
	]{
		Client:         c,
		StatusClient:   c.Status(),
		Recorder:       record.NewFakeRecorder(100),
		ControllerName: aimartifact.ControllerName,
		Reconciler:     &aimartifact.ArtifactReconciler{Scheme: c.Scheme(), APIReader: c},
		Scheme:         c.Scheme(),
	}

	pvc := &corev1.PersistentVolumeClaim{}
	key := client.ObjectKey{Namespace: artifact.Namespace, Name: aimartifact.GenerateCachePvcName(artifact)}
	for range 5 {
		current := &aimv1alpha1.AIMArtifact{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(artifact), current); err != nil {
			t.Fatal(err)
		}
		if _, err := pipeline.Run(ctx, current); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		if err := c.Get(ctx, key, pvc); err == nil {
			return pvc
		}
	}
	t.Fatalf("the controller created no cache PVC %s", key)
	return nil
}
