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

// Package sideload fills an AIMArtifact cache PVC with model files from
// outside the cluster, for clusters that cannot download them.
//
// The artifact is created with reconciliation paused, so the controller starts
// no download. The cache PVC is created under the name, and with the labels,
// size and owner reference, the controller would give it, then filled. Marking
// the artifact Ready and resuming reconciliation makes the controller adopt
// the PVC as its own: it never starts a download Job for a Ready artifact.
package sideload

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimruntimeconfig"
)

// AnnotationSideloadedBy marks an AIMArtifact the CLI created for sideloading.
// The CLI only modifies artifacts that carry it.
const AnnotationSideloadedBy = constants.AimLabelDomain + "/sideloaded-by"

// SideloadedByValue is the value of AnnotationSideloadedBy.
const SideloadedByValue = "aimctl"

// ArtifactRequest describes the AIMArtifact to sideload.
type ArtifactRequest struct {
	Name      string
	Namespace string
	// SourceURI must equal the sourceUri of the AIMProfile model source the
	// artifact should serve, or no AIMProfileCache adopts it.
	SourceURI string
	// ModelID is the model source's modelId, if known.
	ModelID string
	// Size is the size of the model files. The controller sizes the cache PVC
	// from it, and starts a size-check Job if it is missing.
	Size             resource.Quantity
	StorageClassName string
	DownloadFilter   *aimv1alpha1.AIMDownloadFilter
	// ExactDownloadFilter keeps DownloadFilter as given, even when nil: the
	// files are exactly those a model source with that filter selects.
	// Otherwise a nil filter becomes an empty one.
	ExactDownloadFilter bool
	RuntimeConfigName   string
}

// Validate checks the request before anything is created.
func (r ArtifactRequest) Validate() error {
	switch {
	case r.Name == "":
		return fmt.Errorf("artifact name is required")
	case r.SourceURI == "":
		return fmt.Errorf("source URI is required: use the sourceUri of the AIMProfile model source the artifact should serve")
	case r.Size.Sign() <= 0:
		return fmt.Errorf("size must be positive: the controller would otherwise start a size-check Job that needs the network")
	}
	return nil
}

// BuildArtifact builds the paused AIMArtifact for r. Unless the filter is
// exact, an artifact without a download filter gets an empty one, which lets
// it serve a model source with any filter: the files are whatever the user
// uploads.
func BuildArtifact(r ArtifactRequest) *aimv1alpha2.AIMArtifact {
	filter := r.DownloadFilter
	if filter == nil && !r.ExactDownloadFilter {
		filter = &aimv1alpha1.AIMDownloadFilter{}
	}
	return &aimv1alpha2.AIMArtifact{
		TypeMeta: metav1.TypeMeta{APIVersion: aimv1alpha2.GroupVersion.String(), Kind: "AIMArtifact"},
		ObjectMeta: metav1.ObjectMeta{
			Name:      r.Name,
			Namespace: r.Namespace,
			Annotations: map[string]string{
				constants.AnnotationReconciliationPaused: "true",
				AnnotationSideloadedBy:                   SideloadedByValue,
			},
		},
		Spec: aimv1alpha1.AIMArtifactSpec{
			SourceURI:        r.SourceURI,
			ModelID:          r.ModelID,
			Size:             r.Size,
			StorageClassName: r.StorageClassName,
			DownloadFilter:   filter,
			RuntimeConfigRef: aimv1alpha1.RuntimeConfigRef{Name: r.RuntimeConfigName},
		},
	}
}

// CreateOrFetchArtifact creates the paused artifact for r, or returns the
// existing one if an earlier run created it. It refuses an existing artifact
// the CLI did not create or that serves another source.
func CreateOrFetchArtifact(ctx context.Context, c client.Client, r ArtifactRequest) (*aimv1alpha2.AIMArtifact, bool, error) {
	artifact := BuildArtifact(r)
	err := c.Create(ctx, artifact)
	if err == nil {
		return artifact, true, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, false, fmt.Errorf("create AIMArtifact %s/%s: %w", r.Namespace, r.Name, err)
	}

	existing, err := FetchArtifact(ctx, c, r.Namespace, r.Name)
	if err != nil {
		return nil, false, err
	}
	if existing.Spec.SourceURI != r.SourceURI {
		return nil, false, fmt.Errorf("AIMArtifact %s/%s already exists for source %s", r.Namespace, r.Name, existing.Spec.SourceURI)
	}
	if !IsPaused(existing) {
		return nil, false, fmt.Errorf("AIMArtifact %s/%s already exists and is not paused, so its PVC belongs to the controller", r.Namespace, r.Name)
	}
	return existing, false, nil
}

// FetchArtifact reads an artifact and checks that the CLI created it.
func FetchArtifact(ctx context.Context, c client.Client, namespace, name string) (*aimv1alpha2.AIMArtifact, error) {
	artifact := &aimv1alpha2.AIMArtifact{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, artifact); err != nil {
		return nil, fmt.Errorf("fetch AIMArtifact %s/%s: %w", namespace, name, err)
	}
	if artifact.Annotations[AnnotationSideloadedBy] != SideloadedByValue {
		return nil, fmt.Errorf("AIMArtifact %s/%s was not created by aimctl, which only changes artifacts it created", namespace, name)
	}
	return artifact, nil
}

// IsPaused reports whether the controller is ignoring the artifact.
func IsPaused(artifact *aimv1alpha2.AIMArtifact) bool {
	return controllerutils.IsReconciliationPaused(artifact)
}

// FetchRuntimeConfig returns the merged namespace and cluster AIMRuntimeConfig
// the artifact uses, or nil if there is none, exactly as the controller
// resolves it.
func FetchRuntimeConfig(ctx context.Context, c client.Client, artifact *aimv1alpha2.AIMArtifact) (*aimv1alpha1.AIMRuntimeConfigCommon, error) {
	result := aimruntimeconfig.FetchMergedRuntimeConfig(ctx, c, artifact.Spec.Name, artifact.Namespace)
	if result.Error != nil {
		return nil, fmt.Errorf("fetch AIMRuntimeConfig: %w", result.Error)
	}
	return result.Value, nil
}

// asV1alpha1 returns artifact as the v1alpha1 type the controller's builders
// take. Both versions share their spec and status types.
func asV1alpha1(artifact *aimv1alpha2.AIMArtifact) *aimv1alpha1.AIMArtifact {
	return &aimv1alpha1.AIMArtifact{
		TypeMeta:   metav1.TypeMeta{APIVersion: aimv1alpha1.GroupVersion.String(), Kind: "AIMArtifact"},
		ObjectMeta: *artifact.ObjectMeta.DeepCopy(),
		Spec:       *artifact.Spec.DeepCopy(),
		Status:     *artifact.Status.DeepCopy(),
	}
}
