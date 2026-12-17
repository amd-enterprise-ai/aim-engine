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
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"unicode"

	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/aimimage"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/profileyaml"
)

const ReasonBaseImageUnresolved = "BaseImageUnresolved"

// BaseImageUnresolvedError means a weight-replacing copy has no explicit or
// producer-owned AIM runtime reference. Callers surface this separately from
// malformed overrides so users receive the correct remediation.
type BaseImageUnresolvedError struct {
	SourceImage string
}

func (e *BaseImageUnresolvedError) Error() string {
	return fmt.Sprintf(
		"source image %q has no AIM_BASE_IMAGE_REF or spec.baseImageRef; refusing to guess a runtime image",
		e.SourceImage,
	)
}

func IsBaseImageUnresolved(err error) bool {
	var unresolved *BaseImageUnresolvedError
	return errors.As(err, &unresolved)
}

// ProfileCopyCandidate is a resource-neutral profile source used by derivation hosts such as AIMModel.
type ProfileCopyCandidate struct {
	// SourceID identifies a logical definition independently of materialization.
	// SourceGroup identifies the catalog/model or direct resource for provenance
	// and source-load diagnostics.
	SourceID    string
	SourceGroup string
	// LegacyCatalogNaming preserves the old catalog parser's naming inputs,
	// including through explicitly opted-in chains of derived profiles.
	LegacyCatalogNaming bool
	Name                string
	Spec                aimv1alpha2.AIMProfileSpecCommon
	Status              aimv1alpha2.AIMProfileStatus
	BaseImage           string
	YAMLContract        profileyaml.Contract
	// ProfileSetUIDs records the profile-set derivation lineage for loop
	// prevention when profile-set outputs are explicitly made copyable.
	ProfileSetUIDs []string
	// SourceModel is the AIM(Cluster)Model that published or produced this
	// source definition, or nil when the source is not attributed to a model.
	SourceModel *aimv1alpha2.ProfileSourceModel
}

// ProfileCopyRequest describes a resource-neutral profile derivation request.
type ProfileCopyRequest struct {
	Selector      aimv1alpha1.ProfileSelector
	VersionPolicy aimv1alpha1.ProfileVersionPolicy
	Version       string
	Overrides     *aimv1alpha1.ProfileOverrides
	ImageOverride string
}

// MatchesProfileCopySelector returns true when a source profile satisfies all selector fields.
//
// Note: provenance filters (selector.modelRef, selector.role, selector.origin)
// are applied earlier by the caller against the candidate's labels — the
// underlying aimprofile.ProfileCopyCandidate type does not carry labels.
// AIMProfileSet reconcilers filter the source list with
// FilterProvenanceLabels before constructing candidates.
//
// All selector fields use strict equality: an empty selector field is a
// wildcard (matches anything), a non-empty selector field requires the
// candidate's field to equal it. The previous code had a special
// "role=base ⇒ empty source identity counts as a match" branch so that
// `selector.aimId` could double as the TARGET identity for the derived
// profile via PromoteBaseProfileIdentity. CEL on AIMProfileSetSpec and
// AIMModelProfilesSpec now rejects `selector.{aimId,modelId,profileId}`
// when `selector.role=base`, so for role=base derivations the selector
// identity fields are always empty here and the wildcard branch was dead.
// Target identity now lives in `overrides.{aimId,modelId,profileId}` and
// is stamped by ApplyProfileCopyOverrides.
func MatchesProfileCopySelector(candidate ProfileCopyCandidate, selector aimv1alpha1.ProfileSelector) (bool, error) {
	if selector.AimId != "" && candidate.Spec.AimId != selector.AimId {
		return false, nil
	}
	if selector.ModelId != "" && candidate.Spec.ModelId != selector.ModelId {
		return false, nil
	}
	if selector.ProfileId != "" && candidate.Spec.ProfileId != selector.ProfileId {
		return false, nil
	}
	if selector.Engine != "" && candidate.Spec.Engine != selector.Engine {
		return false, nil
	}
	if selector.Metric != "" && candidate.Spec.Metric != selector.Metric {
		return false, nil
	}
	if selector.Precision != "" && candidate.Spec.Precision != selector.Precision {
		return false, nil
	}
	if selector.Type != "" && candidate.Spec.Type != selector.Type {
		return false, nil
	}
	if !MeetsMinimumType(candidate.Spec.Type, selector.MinimumType) {
		return false, nil
	}
	if selector.AcceleratorModel != "" && candidate.Spec.AcceleratorModel != selector.AcceleratorModel {
		return false, nil
	}
	if selector.AcceleratorVendor != "" && candidate.Spec.AcceleratorVendor != selector.AcceleratorVendor {
		return false, nil
	}
	if !matchesPartitioningSelector(selector.AcceleratorPartitioningMode, candidate.Spec.AcceleratorPartitioningMode) {
		return false, nil
	}
	if selector.AcceleratorType != "" && candidate.Spec.AcceleratorType != selector.AcceleratorType {
		return false, nil
	}
	if selector.AcceleratorCount != nil && candidate.Spec.AcceleratorCount != *selector.AcceleratorCount {
		return false, nil
	}
	return MatchesEngineArgs(candidate.Spec.EngineArgs, selector.EngineArgs)
}

// ProfileTypeRank maps a profile optimization tier to a sortable rank where a
// LOWER number is better (optimized=0 > general=1 > preview=2 > unoptimized=3).
// An empty/unset type is treated as unoptimized (the lowest real tier): a
// profile that does not declare its optimization level is handled
// conservatively, so it sorts last and is excluded by the default optimized
// minimumType floor — only auto-selected when a selector opts down to
// minimumType "unoptimized" or "any". The selector-only "any" sentinel maps to
// the largest rank so it never excludes a candidate when used as a floor.
// Unknown/garbage values fall just below unoptimized.
func ProfileTypeRank(t aimv1alpha1.AIMProfileType) int {
	switch t {
	case aimv1alpha1.AIMProfileTypeOptimized:
		return 0
	case aimv1alpha1.AIMProfileTypeGeneral:
		return 1
	case aimv1alpha1.AIMProfileTypePreview:
		return 2
	case aimv1alpha1.AIMProfileTypeUnoptimized, "":
		return 3
	case aimv1alpha1.AIMProfileTypeAny:
		return 1 << 30
	default:
		return 4
	}
}

// MeetsMinimumType reports whether a candidate profile's type satisfies a
// selector's minimumType floor: the candidate must be the floor tier or better.
// An empty floor or the "any" sentinel disables the check (accept every tier).
func MeetsMinimumType(candidate aimv1alpha1.AIMProfileType, minimum aimv1alpha1.AIMProfileTypeFloor) bool {
	if minimum == "" || minimum == aimv1alpha1.AIMProfileTypeFloorAny {
		return true
	}
	return ProfileTypeRank(candidate) <= ProfileTypeRank(aimv1alpha1.AIMProfileType(minimum))
}

// matchesPartitioningSelector implements the partial-order match for
// selector.acceleratorPartitioningMode against a candidate profile's mode.
// Deliberately asymmetric with the spec field (the hyphenless "<C>" prefix
// branch is selector-only):
//
//	selector ""              -> no filter (always matches).
//	selector "unpartitioned" -> candidate mode "" or "unpartitioned".
//	selector "partitioned"   -> candidate mode non-trivial (anything but "" / "unpartitioned").
//	selector "<C>"           -> candidate mode begins with "<C>-" (e.g. "CPX" matches
//	                            "CPX-NPS1", "CPX-NPS4"). Hyphenless = prefix branch.
//	selector "<C>-<M>"       -> exact-string match.
func matchesPartitioningSelector(selectorMode, candidateMode string) bool {
	// Canonicalize both sides so matching is case-insensitive and consistent
	// with the affinity-building seam (see canonicalizePartitioningMode).
	sel := canonicalizePartitioningMode(selectorMode)
	cand := canonicalizePartitioningMode(candidateMode)
	switch sel {
	case "":
		return true
	case PartitioningModeUnpartitioned:
		return cand == "" || cand == PartitioningModeUnpartitioned
	case PartitioningModePartitioned:
		return cand != "" && cand != PartitioningModeUnpartitioned
	default:
		if strings.Contains(sel, "-") {
			return cand == sel
		}
		return strings.HasPrefix(cand, sel+"-")
	}
}

// MatchesEngineArgs returns true when every top-level selector key exists in the source engineArgs
// object with an equal JSON value.
func MatchesEngineArgs(sourceArgs, selectorArgs *apiextensionsv1.JSON) (bool, error) {
	if selectorArgs == nil || len(selectorArgs.Raw) == 0 {
		return true, nil
	}

	sourceMap, err := jsonObject(sourceArgs)
	if err != nil {
		return false, fmt.Errorf("parse source engineArgs: %w", err)
	}
	selectorMap, err := jsonObject(selectorArgs)
	if err != nil {
		return false, fmt.Errorf("parse selector engineArgs: %w", err)
	}

	for key, want := range selectorMap {
		got, ok := sourceMap[key]
		if !ok || !reflect.DeepEqual(got, want) {
			return false, nil
		}
	}
	return true, nil
}

// FilterProfileCopyCandidates applies selector and version-policy matching.
func FilterProfileCopyCandidates(candidates []ProfileCopyCandidate, req ProfileCopyRequest) ([]ProfileCopyCandidate, error) {
	indexes, err := FilterProfileCopyCandidateIndexes(candidates, req)
	if err != nil {
		return nil, err
	}
	filtered := make([]ProfileCopyCandidate, 0, len(indexes))
	for _, index := range indexes {
		filtered = append(filtered, candidates[index])
	}
	return filtered, nil
}

// FilterProfileCopyCandidateIndexes applies selector and version-policy
// matching and returns indexes into the original candidate slice.
func FilterProfileCopyCandidateIndexes(candidates []ProfileCopyCandidate, req ProfileCopyRequest) ([]int, error) {
	if req.VersionPolicy == aimv1alpha1.ProfileVersionPolicyPinned && req.Version == "" {
		return nil, fmt.Errorf("version is required when versionPolicy is pinned")
	}

	matched := make([]int, 0, len(candidates))
	for i, candidate := range candidates {
		ok, err := MatchesProfileCopySelector(candidate, req.Selector)
		if err != nil {
			return nil, err
		}
		if ok {
			matched = append(matched, i)
		}
	}

	switch req.VersionPolicy {
	case aimv1alpha1.ProfileVersionPolicyLatest:
		version := ""
		for _, index := range matched {
			if compareProfileVersions(candidates[index].Status.Version, version) > 0 {
				version = candidates[index].Status.Version
			}
		}
		filtered := matched[:0]
		for _, index := range matched {
			if version != "" && candidates[index].Status.Version == version {
				filtered = append(filtered, index)
			}
		}
		return filtered, nil
	case aimv1alpha1.ProfileVersionPolicyAll:
		return matched, nil
	default:
		if req.Version == "" {
			return matched, nil
		}
		filtered := matched[:0]
		for _, index := range matched {
			if candidates[index].Status.Version == req.Version {
				filtered = append(filtered, index)
			}
		}
		return filtered, nil
	}
}

// ApplyProfileCopyOverrides mutates a source profile spec according to typed profileCopy overrides.
//
// imageOverride and overrides.Image both name the deployment-image override
// for the derived profile; overrides.Image wins when both are set.
func ApplyProfileCopyOverrides(
	source aimv1alpha2.AIMProfileSpecCommon,
	overrides *aimv1alpha1.ProfileOverrides,
	imageOverride string,
	sourceBaseImage string,
	baseImageRegistry string,
) (aimv1alpha2.AIMProfileSpecCommon, error) {
	result := *source.DeepCopy()
	resolvedImageOverride := imageOverride
	if overrides != nil && overrides.Image != "" {
		resolvedImageOverride = overrides.Image
	}
	// sourceIsDeployable + weightsChanged together pick the image-
	// resolution case for ResolveDerivedProfileImage:
	//   - A deployable source is a model-optimized image: its profile is
	//     tuned for a specific model and references that model's weights via
	//     modelSources. When the derivation REPLACES those weights (overrides
	//     supply modelSources) the optimized image no longer matches the new
	//     model, so we resolve back to the lean aim-base runtime and let the
	//     new weights come from overrides.modelSources.
	//   - When the derivation leaves the weights untouched (no
	//     overrides.modelSources) the optimized image and its tuned config
	//     still apply, so we KEEP the optimized source image. This is
	//     what lets a partitioning-only or env-only override stay on the
	//     model-optimized image instead of silently falling back to base.
	//   - A base source (BYO custom-model flow) already IS the runtime
	//     image and must not descend to its own AIM_BASE_IMAGE_REF (the FROM
	//     line of aim-base itself, e.g. vllm-openai-rocm).
	weightsChanged := overrides != nil && len(overrides.ModelSources) > 0
	resolvedImage, err := ResolveDerivedProfileImage(
		resolvedImageOverride,
		sourceBaseImage,
		source.Image,
		IsProfileDeployable(source),
		weightsChanged,
		baseImageRegistry,
	)
	if err != nil {
		return aimv1alpha2.AIMProfileSpecCommon{}, err
	}
	result.Image = resolvedImage

	if overrides == nil {
		return result, nil
	}

	// Identity overrides — applied FIRST so the subsequent modelSources
	// auto-derivation can only fill in modelId when the user didn't
	// explicitly override it. AimId/ProfileId have no auto-derivation
	// fallback; their values are only set when explicitly overridden.
	if overrides.AimId != "" {
		result.AimId = overrides.AimId
	}
	if overrides.ModelId != "" {
		result.ModelId = overrides.ModelId
	}
	if overrides.ProfileId != "" {
		result.ProfileId = overrides.ProfileId
	}

	if overrides.ModelSources != nil {
		result.ModelSources = copyModelSources(overrides.ModelSources)
		// Auto-derive modelId from modelSources[0] ONLY when the caller
		// didn't explicitly set overrides.ModelId. This preserves the
		// historical convenience for role=deployable remixes where
		// changing modelSources usually implies a new model identity,
		// while still letting an explicit overrides.ModelId win
		// (required for role=base derivations by CEL).
		if overrides.ModelId == "" && len(result.ModelSources) > 0 && result.ModelSources[0].ModelID != "" {
			result.ModelId = result.ModelSources[0].ModelID
		}
	}
	result.Features = MergeFeatures(result.Features, overrides.Features)
	if overrides.AcceleratorModel != "" {
		result.AcceleratorModel = overrides.AcceleratorModel
	}
	if overrides.AcceleratorVendor != "" {
		result.AcceleratorVendor = overrides.AcceleratorVendor
	}
	if overrides.AcceleratorCount != nil {
		result.AcceleratorCount = *overrides.AcceleratorCount
	}
	if overrides.AcceleratorPartitioningMode != "" {
		result.AcceleratorPartitioningMode = overrides.AcceleratorPartitioningMode
	}

	result.ContainerEnv = MergeContainerEnv(result.ContainerEnv, overrides.ContainerEnv)
	result.EngineEnv = MergeEngineEnv(result.EngineEnv, overrides.EngineEnv)

	mergedArgs, err := MergeEngineArgs(result.EngineArgs, overrides.EngineArgs)
	if err != nil {
		return aimv1alpha2.AIMProfileSpecCommon{}, err
	}
	result.EngineArgs = mergedArgs

	return result, nil
}

// MergeFeatures returns the stable set union of two feature-token lists.
// Source order is preserved and new values are appended in declaration order.
//
// Feature tokens are additive by construction: they are projected into the
// runtime profile YAML as metadata.features, which the image reads to decide
// which capabilities to build. Removing a token the source advertised would
// disable a capability the profile author enabled, so union is the only
// sound merge.
func MergeFeatures(source, overrides []string) []string {
	if len(source) == 0 && len(overrides) == 0 {
		return nil
	}

	result := make([]string, 0, len(source)+len(overrides))
	seen := make(map[string]struct{}, len(source)+len(overrides))
	for _, feature := range append(append([]string(nil), source...), overrides...) {
		if _, exists := seen[feature]; exists {
			continue
		}
		seen[feature] = struct{}{}
		result = append(result, feature)
	}
	return result
}

// MergeContainerEnv merges env vars by name, overriding matching base entries.
func MergeContainerEnv(base, overrides []corev1.EnvVar) []corev1.EnvVar {
	if len(base) == 0 && len(overrides) == 0 {
		return nil
	}

	result := make([]corev1.EnvVar, len(base))
	copy(result, base)

	indexByName := make(map[string]int, len(result))
	for i := range result {
		indexByName[result[i].Name] = i
	}
	for _, envVar := range overrides {
		if idx, ok := indexByName[envVar.Name]; ok {
			result[idx] = *envVar.DeepCopy()
			continue
		}
		indexByName[envVar.Name] = len(result)
		result = append(result, *envVar.DeepCopy())
	}
	return result
}

// MergeEngineEnv merges engine env maps with override values winning on key conflicts.
func MergeEngineEnv(base, overrides map[string]string) map[string]string {
	if len(base) == 0 && len(overrides) == 0 {
		return nil
	}

	result := make(map[string]string, len(base)+len(overrides))
	for key, value := range base {
		result[key] = value
	}
	for key, value := range overrides {
		result[key] = value
	}
	return result
}

// MergeEngineArgs shallow-merges two JSON objects, overriding matching top-level keys.
func MergeEngineArgs(base, overrides *apiextensionsv1.JSON) (*apiextensionsv1.JSON, error) {
	if (base == nil || len(base.Raw) == 0) && (overrides == nil || len(overrides.Raw) == 0) {
		return nil, nil
	}

	if overrides == nil || len(overrides.Raw) == 0 {
		return cloneJSON(base), nil
	}

	baseMap, err := jsonObject(base)
	if err != nil {
		return nil, fmt.Errorf("parse base engineArgs: %w", err)
	}
	overrideMap, err := jsonObject(overrides)
	if err != nil {
		return nil, fmt.Errorf("parse override engineArgs: %w", err)
	}
	for key, value := range overrideMap {
		baseMap[key] = value
	}

	raw, err := json.Marshal(baseMap)
	if err != nil {
		return nil, fmt.Errorf("marshal merged engineArgs: %w", err)
	}
	return &apiextensionsv1.JSON{Raw: raw}, nil
}

// ResolveDerivedProfileImage determines the deployment image for a derived profile.
//
// Resolution order:
//
//  1. imageOverride (typed profileCopy override) wins outright.
//  2. When sourceIsDeployable is false (the BYO custom-model flow: the
//     source profile is itself a `base`-role profile emitted from an
//     aim-base image), sourceImage IS already the runtime image we want.
//     Skipping base-image resolution here is essential: a base profile's
//     sourceBaseImage is the FROM line of aim-base itself
//     (e.g. `docker.io/vllm/vllm-openai-rocm:v0.16.0`), which is *not* a
//     deployable AIM image. Deploying that upstream image would bypass the AIM
//     runtime contract and break the predictor pod. Custom-model derivations
//     therefore deploy on the base image
//     declared by their base AIMModel; weights come from
//     `overrides.modelSources`, not from the upstream base image.
//  3. When the source is deployable but the derivation does NOT change the
//     weights (weightsChanged is false, i.e. overrides supply no
//     modelSources), keep the optimized sourceImage. The model-optimized
//     image and its tuned engine config still apply, so a partitioning-only
//     or env-only override stays on it instead of falling back to the lean
//     base runtime. Resolving to the base image here would discard the model
//     optimizations and silently downgrade the deployment.
//  4. sourceBaseImage (the AIM_BASE_IMAGE_REF the inspector extracted from
//     the source image) is deployed from baseImageRegistry, or from
//     sourceImage's registry and org when that is unset, so a mirror of the
//     model images also covers aim-base. Its tag is kept, except that a
//     pre-release tag of the MAJOR.MINOR aim-base scheme (-rcN, -prN-rcN,
//     -preview) becomes the published MAJOR.MINOR rolling tag (see
//     aimimage.ResolveBaseImage). This is the fine-tuned flow: source is a
//     model-optimized image, the derivation REPLACES its weights via
//     overrides.modelSources, and we resolve back to the matching aim-base
//     runtime.
//  5. If AIM_BASE_IMAGE_REF is absent, return a controlled error rather than
//     deriving a runtime from the source image's tag or registry.
//
// weightsChanged is true when the derivation replaces the source profile's
// model weights (overrides.modelSources is non-empty). It only gates the
// deployable-source base-image resolution: a base source and an explicit imageOverride both
// resolve identically regardless of whether weights changed.
func ResolveDerivedProfileImage(
	imageOverride, sourceBaseImage, sourceImage string,
	sourceIsDeployable, weightsChanged bool,
	baseImageRegistry string,
) (string, error) {
	if imageOverride != "" {
		return imageOverride, nil
	}
	if !sourceIsDeployable {
		return sourceImage, nil
	}
	if !weightsChanged {
		return sourceImage, nil
	}
	if sourceBaseImage != "" {
		return aimimage.ResolveBaseImage(sourceBaseImage, sourceImage, baseImageRegistry), nil
	}
	return "", &BaseImageUnresolvedError{SourceImage: sourceImage}
}

// ResolveDerivedProfileBaseImage returns the runtime image that a subsequent
// weight-replacing derivation should use.
//
// For a deployable source, a weight-replacing derivation keeps the producer's
// canonical sourceBaseImage as lineage even though the deployment image may
// come from another registry or a rolling tag. This lets each downstream owner
// resolve it against its own registry and avoids resolving an already-resolved
// reference. For a base-role source, the
// source image itself becomes the reusable lineage; carrying that image's own
// AIM_BASE_IMAGE_REF would descend one layer too far on the next copy (for
// example from aim-base to its upstream vLLM FROM image). An explicit image
// override establishes the runtime when it accompanies replaced weights or
// replaces a base-role runtime image. On a configuration-only copy of a
// deployable source the override is a model-optimized image, not a clean
// runtime, so the copy keeps the source lineage like other
// configuration-only copies.
func ResolveDerivedProfileBaseImage(
	sourceBaseImage string,
	derivedImage string,
	imageOverride string,
	overrides *aimv1alpha1.ProfileOverrides,
	sourceIsDeployable bool,
) string {
	weightsChanged := overrides != nil && len(overrides.ModelSources) > 0
	if overrides != nil && overrides.Image != "" {
		imageOverride = overrides.Image
	}
	if imageOverride != "" && (weightsChanged || !sourceIsDeployable) {
		return imageOverride
	}
	if weightsChanged {
		if sourceIsDeployable && sourceBaseImage != "" {
			return sourceBaseImage
		}
		return derivedImage
	}
	return sourceBaseImage
}

func compareVersionStrings(left, right string) int {
	switch {
	case left == right:
		return 0
	case left == "":
		return -1
	case right == "":
		return 1
	}

	leftTokens := tokenizeVersionString(left)
	rightTokens := tokenizeVersionString(right)
	for i := 0; i < len(leftTokens) && i < len(rightTokens); i++ {
		if leftTokens[i] == rightTokens[i] {
			continue
		}
		leftNumber, leftIsNumber := parseNumericToken(leftTokens[i])
		rightNumber, rightIsNumber := parseNumericToken(rightTokens[i])
		switch {
		case leftIsNumber && rightIsNumber:
			if leftNumber > rightNumber {
				return 1
			}
			return -1
		case leftTokens[i] > rightTokens[i]:
			return 1
		default:
			return -1
		}
	}

	switch {
	case len(leftTokens) > len(rightTokens):
		return 1
	case len(leftTokens) < len(rightTokens):
		return -1
	case left > right:
		return 1
	default:
		return -1
	}
}

func tokenizeVersionString(value string) []string {
	if value == "" {
		return nil
	}

	tokens := make([]string, 0, len(value))
	start := 0
	lastWasDigit := unicode.IsDigit(rune(value[0]))
	for i, r := range value {
		currentIsDigit := unicode.IsDigit(r)
		if i == 0 {
			continue
		}
		if currentIsDigit == lastWasDigit {
			continue
		}
		tokens = append(tokens, value[start:i])
		start = i
		lastWasDigit = currentIsDigit
	}
	tokens = append(tokens, value[start:])
	return tokens
}

func parseNumericToken(value string) (int, bool) {
	if value == "" {
		return 0, false
	}

	total := 0
	for _, r := range value {
		if !unicode.IsDigit(r) {
			return 0, false
		}
		total = total*10 + int(r-'0')
	}
	return total, true
}

func jsonObject(value *apiextensionsv1.JSON) (map[string]any, error) {
	if value == nil || len(value.Raw) == 0 {
		return map[string]any{}, nil
	}

	var decoded any
	if err := json.Unmarshal(value.Raw, &decoded); err != nil {
		return nil, err
	}
	object, ok := decoded.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected JSON object")
	}
	return object, nil
}

func cloneJSON(value *apiextensionsv1.JSON) *apiextensionsv1.JSON {
	if value == nil {
		return nil
	}
	out := &apiextensionsv1.JSON{Raw: make([]byte, len(value.Raw))}
	copy(out.Raw, value.Raw)
	return out
}

func copyModelSources(in []aimv1alpha1.AIMModelSource) []aimv1alpha1.AIMModelSource {
	if len(in) == 0 {
		return nil
	}
	out := make([]aimv1alpha1.AIMModelSource, len(in))
	copy(out, in)
	return out
}
