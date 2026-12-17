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

package sideload

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimprofilecache"
)

// ArtifactNameFor returns the name of the artifact aimctl sideloads for a
// model source: derived from the source URI, with a hash of the URI and the
// filter so that sources selecting different files get different artifacts.
func ArtifactNameFor(sourceURI string, filter *aimv1alpha1.AIMDownloadFilter) (string, error) {
	hashInputs := []any{sourceURI}
	if filter != nil {
		hashInputs = append(hashInputs, aimprofilecache.CanonicalDownloadFilter(filter))
	}
	return utils.GenerateDerivedName(
		[]string{strings.ReplaceAll(sourceURI, ".", "-")},
		utils.WithHashSource(hashInputs...),
	)
}

// FindServingArtifacts returns the live shared artifacts in namespace that a
// Shared AIMProfileCache would use for a model source with sourceURI and
// filter, judged by the profile cache controller's own rules.
func FindServingArtifacts(
	ctx context.Context,
	c client.Client,
	namespace, sourceURI string,
	filter *aimv1alpha1.AIMDownloadFilter,
) ([]aimv1alpha2.AIMArtifact, error) {
	var list aimv1alpha2.AIMArtifactList
	if err := c.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return nil, fmt.Errorf("list AIMArtifacts in %s: %w", namespace, err)
	}
	var serving []aimv1alpha2.AIMArtifact
	for i := range list.Items {
		if Serves(&list.Items[i], sourceURI, filter) {
			serving = append(serving, list.Items[i])
		}
	}
	return serving, nil
}

// Serves reports whether a Shared AIMProfileCache in the artifact's namespace
// would use the artifact for a model source with sourceURI and filter.
func Serves(artifact *aimv1alpha2.AIMArtifact, sourceURI string, filter *aimv1alpha1.AIMDownloadFilter) bool {
	if artifact.DeletionTimestamp != nil || artifact.Spec.SourceURI != sourceURI {
		return false
	}
	sharedCache := &aimv1alpha2.AIMProfileCache{Spec: aimv1alpha2.AIMProfileCacheSpec{Mode: aimv1alpha2.ProfileCacheModeShared}}
	return aimprofilecache.ArtifactAdoptableBy(sharedCache, asV1alpha1(artifact)) &&
		aimprofilecache.ArtifactFilterServes(artifact.Spec.DownloadFilter, filter)
}

// ListArtifacts lists the AIMArtifacts of every namespace the user may list
// cluster-wide, or else of fallbackNamespace. allNamespaces reports which.
func ListArtifacts(ctx context.Context, c client.Client, fallbackNamespace string) (artifacts []aimv1alpha2.AIMArtifact, allNamespaces bool, err error) {
	var list aimv1alpha2.AIMArtifactList
	err = c.List(ctx, &list)
	if apierrors.IsForbidden(err) {
		err = c.List(ctx, &list, client.InNamespace(fallbackNamespace))
		if err != nil {
			return nil, false, fmt.Errorf("list AIMArtifacts in %s: %w", fallbackNamespace, err)
		}
		return list.Items, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("list AIMArtifacts: %w", err)
	}
	return list.Items, true, nil
}
