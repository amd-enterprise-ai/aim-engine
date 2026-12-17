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

package bundle

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/runtime"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimclustermodelsource"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimmodel"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimprofilecache"
)

const aimGroup = "aim.eai.amd.com"

// Source is a model source the bundle's resources need.
type Source struct {
	aimv1alpha1.AIMModelSource
	// RequiredBy names the resources that declare the source.
	RequiredBy []string
}

// Key identifies the files the source selects: sources with the same key are
// one source.
func (s Source) Key() string {
	return sourceKey(s.AIMModelSource)
}

// Issue is a resource whose model sources could not be resolved.
type Issue struct {
	Resource string `json:"resource"`
	Reason   string `json:"reason"`
	// Image is the image or image filter the reason is about, if any.
	Image string `json:"image,omitempty"`
	// NeedsRegistry is set when the only cause is that Image was not read
	// from its registry yet, so resolving with registry access settles it.
	NeedsRegistry bool `json:"needsRegistry,omitempty"`
}

// Resolution is what a bundle's resources need, before anything is fetched.
type Resolution struct {
	Sources    []Source
	Unresolved []Issue
	// RuntimeConfig is the bundle's AIMClusterRuntimeConfig "default", if it has
	// one. Its download filter selects the files of sources without their own.
	RuntimeConfig *aimv1alpha1.AIMRuntimeConfigCommon
	// Images and ImageLists are what the registries told about the images the
	// resources name, for the lock.
	Images     []LockedImage
	ImageLists []ImageList
}

// resolver accumulates a Resolution.
type resolver struct {
	*Resolution
	index  map[string]int
	images Images
	read   map[string]imageResult
}

type imageResult struct {
	image *LockedImage
	err   error
}

func (r *resolver) add(source aimv1alpha1.AIMModelSource, requiredBy string) {
	key := sourceKey(source)
	if i, ok := r.index[key]; ok {
		r.Sources[i].RequiredBy = append(r.Sources[i].RequiredBy, requiredBy)
		return
	}
	r.index[key] = len(r.Sources)
	r.Sources = append(r.Sources, Source{AIMModelSource: source, RequiredBy: []string{requiredBy}})
}

func (r *resolver) issue(resource, reason string) {
	r.Unresolved = append(r.Unresolved, Issue{Resource: resource, Reason: reason})
}

func (r *resolver) imageIssue(resource, image string, err error, reason string) {
	r.Unresolved = append(r.Unresolved, Issue{Resource: resource, Reason: reason, Image: image, NeedsRegistry: errors.Is(err, ErrImageNotRead)})
}

// addImage adds the model sources of the profiles inside an AIM image, each
// required by the resource with the names of the profiles that use it.
// detail, if set, says how the resource came to the image.
func (r *resolver) addImage(ctx context.Context, resource, detail, image string) error {
	requiredBy := resource
	if detail != "" {
		requiredBy = fmt.Sprintf("%s (%s)", resource, detail)
		detail += ", "
	}
	result, ok := r.read[image]
	if !ok {
		result.err = ErrImageNotRead
		if r.images != nil {
			result.image, result.err = r.images.Image(ctx, image)
		}
		if result.err != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		r.read[image] = result
		if result.err == nil {
			r.Images = append(r.Images, *result.image)
		}
	}
	switch {
	case errors.Is(result.err, ErrImageNotRead):
		r.imageIssue(requiredBy, image, result.err, fmt.Sprintf("runs image %s, whose profiles were not read from its registry yet; resolve the bundle with registry access", image))
		return nil
	case result.err != nil:
		r.imageIssue(requiredBy, image, result.err, fmt.Sprintf("runs image %s, which could not be read: %v", image, result.err))
		return nil
	}

	var keys []string
	sources := map[string]aimv1alpha1.AIMModelSource{}
	profiles := map[string][]string{}
	for _, profile := range result.image.Profiles {
		for _, source := range profile.ModelSources {
			key := sourceKey(source)
			if _, seen := sources[key]; !seen {
				keys = append(keys, key)
				sources[key] = source
			}
			profiles[key] = append(profiles[key], profile.Name)
		}
	}
	switch {
	case len(keys) == 0 && result.image.AimID == "":
		r.imageIssue(requiredBy, image, nil, fmt.Sprintf("runs base image %s, whose %d profiles name no model; the models derived from it declare their model sources", image, len(result.image.Profiles)))
	case len(keys) == 0:
		r.imageIssue(requiredBy, image, nil, fmt.Sprintf("runs image %s, none of whose %d profiles names a model to download", image, len(result.image.Profiles)))
	}
	for _, key := range keys {
		noun := "profile"
		if len(profiles[key]) > 1 {
			noun = "profiles"
		}
		r.add(sources[key], fmt.Sprintf("%s (%s%s %s)", resource, detail, noun, strings.Join(profiles[key], ", ")))
	}
	return nil
}

// Resolve finds the model sources the documents declare, the way the
// controller derives them:
//   - AIM(Cluster)Model with spec.modelId: aimmodel.EffectiveModelSource.
//   - AIM(Cluster)Model with spec.image: the model sources of the profiles
//     inside the image, which images reads.
//   - AIM(Cluster)Model with spec.profiles, and AIM(Cluster)ProfileSet: the
//     overrides.modelSources of the derivation.
//   - AIMClusterModelSource spec.models: each declaration as the
//     AIMClusterModel the controller builds from it. Its spec.images and
//     spec.filters: the images images lists, as image models.
//   - AIM(Cluster)Profile: spec.modelSources.
//
// Sources that select the same files of the same URI are merged. A nil
// images leaves image models unresolved.
func Resolve(ctx context.Context, documents []Document, images Images) (*Resolution, error) {
	r := &resolver{Resolution: &Resolution{}, index: map[string]int{}, images: images, read: map[string]imageResult{}}
	add, issue := r.add, func(document Document, reason string) { r.issue(document.Ref(), reason) }

	for _, document := range documents {
		object := document.Object
		if object.GroupVersionKind().Group != aimGroup {
			continue
		}
		switch object.GetKind() {
		case "AIMModel", "AIMClusterModel":
			var spec aimv1alpha1.AIMModelSpec
			if err := decodeSpec(document, &spec); err != nil {
				return nil, err
			}
			if aimmodel.PublishesCatalog(&spec) {
				if err := r.addImage(ctx, document.Ref(), "", spec.Image); err != nil {
					return nil, err
				}
				continue
			}
			sources, reason := modelSources(&spec)
			if reason != "" {
				issue(document, reason)
			}
			for _, source := range sources {
				add(source, document.Ref())
			}

		case "AIMClusterModelSource":
			var spec aimv1alpha1.AIMClusterModelSourceSpec
			if err := decodeSpec(document, &spec); err != nil {
				return nil, err
			}
			owner := &aimv1alpha1.AIMClusterModelSource{Spec: spec}
			owner.Name = object.GetName()
			for _, declaration := range spec.Models {
				model, err := aimclustermodelsource.BuildDeclaredClusterModel(owner, declaration)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", document.Ref(), err)
				}
				add(aimmodel.EffectiveModelSource(&model.Spec), fmt.Sprintf("%s (model %s)", document.Ref(), declaration.ModelID))
			}
			for _, filter := range aimclustermodelsource.EffectiveFilters(spec) {
				listed, err := r.listImages(ctx, owner.Name, spec, filter)
				if err != nil {
					if ctx.Err() != nil {
						return nil, ctx.Err()
					}
					r.imageIssue(document.Ref(), filter.Image, err, fmt.Sprintf("selects images by %q, which %v", filter.Image, listError(err)))
					continue
				}
				for _, image := range listed {
					if err := r.addImage(ctx, document.Ref(), "image "+image, image); err != nil {
						return nil, err
					}
				}
			}

		case "AIMProfileSet", "AIMClusterProfileSet":
			var spec aimv1alpha1.AIMProfileSetSpec
			if err := decodeSpec(document, &spec); err != nil {
				return nil, err
			}
			if spec.Overrides == nil || len(spec.Overrides.ModelSources) == 0 {
				issue(document, "copies the model sources of the profiles it selects; set spec.overrides.modelSources, or add those profiles to the bundle")
				continue
			}
			for _, source := range spec.Overrides.ModelSources {
				add(source, document.Ref())
			}

		case "AIMProfile", "AIMClusterProfile":
			var spec struct {
				ModelSources []aimv1alpha1.AIMModelSource `json:"modelSources,omitempty"`
			}
			if err := decodeSpec(document, &spec); err != nil {
				return nil, err
			}
			for _, source := range spec.ModelSources {
				add(source, document.Ref())
			}

		case "AIMClusterRuntimeConfig":
			if object.GetName() != "default" {
				continue
			}
			var spec aimv1alpha1.AIMClusterRuntimeConfigSpec
			if err := decodeSpec(document, &spec); err != nil {
				return nil, err
			}
			r.RuntimeConfig = &spec.AIMRuntimeConfigCommon
		}
	}
	return r.Resolution, nil
}

func (r *resolver) listImages(ctx context.Context, source string, spec aimv1alpha1.AIMClusterModelSourceSpec, filter aimv1alpha1.ModelSourceFilter) ([]string, error) {
	if r.images == nil {
		return nil, ErrImageNotRead
	}
	listed, err := r.images.List(ctx, source, spec, filter)
	if err != nil {
		return nil, err
	}
	r.ImageLists = append(r.ImageLists, ImageList{
		Source: source, Registry: spec.Registry, Versions: spec.Versions, Filter: filter, Images: listed,
	})
	return listed, nil
}

func listError(err error) string {
	if errors.Is(err, ErrImageNotRead) {
		return "were not listed from the registry yet; resolve the bundle with registry access"
	}
	return "could not be listed: " + err.Error()
}

// modelSources returns the model sources of an AIM(Cluster)Model spec that
// does not publish its image's profiles, or why it has none.
func modelSources(spec *aimv1alpha1.AIMModelSpec) ([]aimv1alpha1.AIMModelSource, string) {
	if cause := aimmodel.NoProfilesCause(spec); cause != "" {
		return nil, "produces no AIMProfiles: " + cause
	}
	if spec.ModelID != "" {
		return []aimv1alpha1.AIMModelSource{aimmodel.EffectiveModelSource(spec)}, ""
	}
	derivation := aimmodel.DerivationSpec(spec)
	if derivation == nil {
		return nil, "declares no model sources"
	}
	if derivation.Overrides == nil || len(derivation.Overrides.ModelSources) == 0 {
		return nil, "copies the model sources of the profiles it derives from; set spec.profiles.overrides.modelSources, or add those profiles to the bundle"
	}
	return derivation.Overrides.ModelSources, ""
}

func decodeSpec(document Document, into any) error {
	spec, ok := document.Object.Object["spec"].(map[string]any)
	if !ok {
		return nil
	}
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(spec, into); err != nil {
		return fmt.Errorf("%s in %s: %w", document.Ref(), document.Path, err)
	}
	return nil
}

// sourceKey identifies the files a source selects: its URI and its download
// filter in canonical form. A missing filter and an empty one select
// different files, so they get different keys.
func sourceKey(source aimv1alpha1.AIMModelSource) string {
	if source.DownloadFilter == nil {
		return source.SourceURI
	}
	filter := aimprofilecache.CanonicalDownloadFilter(source.DownloadFilter)
	return source.SourceURI + " include=" + strings.Join(filter.Include, ",") + " exclude=" + strings.Join(filter.Exclude, ",")
}
