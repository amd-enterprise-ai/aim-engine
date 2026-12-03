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

package aimservice

import (
	"context"
	"strings"

	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimprofile"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/profilecache"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/profileyaml"
)

// isNotFoundLike treats both API-server 404s and cache-Lister
// "no kind X is registered" style misses as a normal "no such object"
// outcome. The watch fan-out is best-effort and a missing profile is the
// dominant case (cache not yet primed, profile already GC'd) — collapsing
// these into a single non-noisy branch keeps the diagnostic log focused
// on real failures (e.g. transport errors, perms).
func isNotFoundLike(err error) bool {
	return apierrors.IsNotFound(err)
}

// Field index keys live on the AIMService so watch handlers can do O(1)
// lookups into the controller-runtime cache instead of paging all services
// in the namespace on every profile/model event.
const (
	// ServiceModelNameIndex maps `.spec.model.name` (when set) onto the
	// AIMService. Used by AIM(Cluster)Model and AIM(Cluster)Profile
	// watchers so a model rename or status change fans out to all
	// services authored as `spec.model.name=foo`.
	ServiceModelNameIndex = ".spec.model.name"

	// ServiceSelectorModelRefIndex maps
	// `.spec.profile.selector.modelRef.name` onto the AIMService. Used by
	// the same watchers so the desugared (`spec.profile.selector.modelRef`
	// authored directly) form reaches the same set of services as the
	// shortcut (`spec.model.name`).
	ServiceSelectorModelRefIndex = ".spec.profile.selector.modelRef.name"

	// ServiceSelectorAimIdIndex maps `.spec.profile.selector.aimId` onto
	// the AIMService so AIMProfile events fan out to selector-driven
	// services that narrow on aimId (the primary narrowing axis the
	// v1alpha2 CEL guarantees is set when modelRef is absent).
	ServiceSelectorAimIdIndex = ".spec.profile.selector.aimId"

	// ServiceModelImageIndex maps `.spec.model.image` onto the AIMService
	// so AIM(Cluster)Model events fan out to the v1alpha2 image-shape
	// quick-start services that point at the same image. Required by
	// resolveByImage: when the operator auto-creates a dedicated
	// AIMModel for an image-shape service, the model's eventual Ready
	// transition has to re-queue the service so the resolver can
	// promote `needsAutoModel=true` into a resolved profile.
	ServiceModelImageIndex = ".spec.model.image"

	// ServiceResolvedProfileIndex maps `.status.resolvedProfile` as
	// "<scope>/<name>" onto the AIMService. It routes profile and cache
	// events to every service that resolved the profile, whatever the
	// spec shape (for example spec.model.image with an auto-created model).
	ServiceResolvedProfileIndex = ".status.resolvedProfile"

	// ServiceResourceNodeMatchIndex selects profile-pipeline services whose
	// spec.resources must be re-evaluated directly against Nodes. The profile's
	// own status may remain NotAvailable when a smaller service override starts
	// or stops fitting, so a profile event cannot reliably provide this wakeup.
	ServiceResourceNodeMatchIndex = ".spec.resources.profileNodeMatch"

	serviceResourceNodeMatchIndexValue = "true"
)

// RegisterWatches installs the field indexers and watches that feed the
// profile-based AIMService pipeline.
//
// Indexes:
//   - ServiceProfileIndex (existing): name-driven services.
//   - ServiceModelNameIndex: spec.model.name shortcut.
//   - ServiceSelectorModelRefIndex: explicit selector.modelRef.name.
//   - ServiceSelectorAimIdIndex: selector.aimId.
//   - ServiceResolvedProfileIndex: status.resolvedProfile (any spec shape).
//   - ServiceResourceNodeMatchIndex: profile services with spec.resources.
//
// Watch sources:
//   - Node -> services whose merged service resources need node matching
//   - AIMProfile  -> namespace profile events (name + source-model label and
//     its image + spec.aimId)
//   - AIMClusterProfile -> cluster profile events fan out across all namespaces
//   - AIMProfileCache -> downstream cache state
//   - AIMModel / AIMClusterModel -> upstream model state for model-driven
//     services (status.managedProfiles drives downstream profile readiness).
//   - AIMRuntimeConfig / AIMClusterRuntimeConfig -> services that read the
//     merged runtime config (routing, label propagation).
//   - ResourceClaimTemplate -> the owning DRA service, when the cluster
//     serves resource.k8s.io/v1.
func RegisterWatches(ctx context.Context, mgr manager.Manager, b *builder.Builder, c client.Client) (*builder.Builder, error) {
	if err := registerServiceIndexes(ctx, mgr); err != nil {
		return nil, err
	}

	// Services with resource overrides match nodes themselves, so the DRA
	// inventory changes which nodes match, like node changes.
	b = utils.WatchAMDGPUDRAInventory(b, mgr.GetRESTMapper(), handler.EnqueueRequestsFromMapFunc(findServicesForResourceNodeChange(c)))
	// The ResourceClaimTemplates DRA services claim GPUs from. Reconcile lists
	// them through the cache, so the informer must be started here.
	if utils.ResourceSliceAPIAvailable(mgr.GetRESTMapper()) {
		b = b.Owns(&resourcev1.ResourceClaimTemplate{})
	}
	return b.
		Watches(
			&corev1.Node{},
			handler.EnqueueRequestsFromMapFunc(findServicesForResourceNodeChange(c)),
			builder.WithPredicates(serviceResourceNodeChangePredicate()),
		).
		Watches(
			&aimv1alpha1.AIMArtifact{},
			handler.EnqueueRequestsFromMapFunc(findServicesForAdapterArtifact(c)),
			builder.WithPredicates(adapterArtifactRelevantChangePredicate()),
		).
		Watches(
			&aimv1alpha2.AIMProfile{},
			handler.EnqueueRequestsFromMapFunc(findServicesForProfile(c)),
			builder.WithPredicates(profileRelevantChangePredicate()),
		).
		Watches(
			&aimv1alpha2.AIMClusterProfile{},
			handler.EnqueueRequestsFromMapFunc(findServicesForClusterProfile(c)),
			builder.WithPredicates(profileRelevantChangePredicate()),
		).
		Watches(
			&aimv1alpha2.AIMProfileCache{},
			handler.EnqueueRequestsFromMapFunc(findServicesForProfileCache(c)),
			builder.WithPredicates(profileCacheRelevantChangePredicate()),
		).
		Watches(
			&aimv1alpha2.AIMModel{},
			handler.EnqueueRequestsFromMapFunc(findServicesForModel(c)),
			builder.WithPredicates(modelRelevantChangePredicate()),
		).
		Watches(
			&aimv1alpha2.AIMClusterModel{},
			handler.EnqueueRequestsFromMapFunc(findServicesForClusterModel(c)),
			builder.WithPredicates(modelRelevantChangePredicate()),
		).
		Watches(
			&aimv1alpha1.AIMRuntimeConfig{},
			handler.EnqueueRequestsFromMapFunc(findServicesForRuntimeConfig(c)),
		).
		Watches(
			&aimv1alpha1.AIMClusterRuntimeConfig{},
			handler.EnqueueRequestsFromMapFunc(findServicesForClusterRuntimeConfig(c)),
		), nil
}

// registerServiceIndexes wires the field indexers the AIMService controller
// relies on for event-driven fan-out (profile/model lookups and adapter
// artifact lineage). Split out of RegisterWatches to keep that function's
// branching within the linter's cyclomatic budget.
func registerServiceIndexes(ctx context.Context, mgr manager.Manager) error {
	indexers := []struct {
		key    string
		mapper func(client.Object) []string
	}{
		{aimv1alpha1.AIMServiceProfileIndexKey, indexServiceProfileName},
		{ServiceModelNameIndex, indexServiceModelName},
		{ServiceSelectorModelRefIndex, indexServiceSelectorModelRef},
		{ServiceSelectorAimIdIndex, indexServiceSelectorAimID},
		{ServiceModelImageIndex, indexServiceModelImage},
		{ServiceResolvedProfileIndex, indexServiceResolvedProfile},
		{ServiceResourceNodeMatchIndex, indexServiceResourceNodeMatch},
		{aimv1alpha1.AIMServiceAdapterArtifactIndexKey, indexServiceAdapterArtifacts},
	}

	for _, idx := range indexers {
		if err := mgr.GetFieldIndexer().IndexField(ctx, &aimv1alpha2.AIMService{}, idx.key, idx.mapper); err != nil {
			return err
		}
	}
	return nil
}

func indexServiceProfileName(obj client.Object) []string {
	svc, ok := obj.(*aimv1alpha2.AIMService)
	if !ok || svc.Spec.Profile == nil || svc.Spec.Profile.Name == "" {
		return nil
	}
	return []string{svc.Spec.Profile.Name}
}

func indexServiceModelName(obj client.Object) []string {
	svc, ok := obj.(*aimv1alpha2.AIMService)
	if !ok || svc.Spec.Model == nil || svc.Spec.Model.Name == nil || *svc.Spec.Model.Name == "" {
		return nil
	}
	return []string{*svc.Spec.Model.Name}
}

func indexServiceSelectorModelRef(obj client.Object) []string {
	svc, ok := obj.(*aimv1alpha2.AIMService)
	if !ok || svc.Spec.Profile == nil || svc.Spec.Profile.Selector == nil ||
		svc.Spec.Profile.Selector.ModelRef == nil || svc.Spec.Profile.Selector.ModelRef.Name == "" {
		return nil
	}
	return []string{svc.Spec.Profile.Selector.ModelRef.Name}
}

func indexServiceSelectorAimID(obj client.Object) []string {
	svc, ok := obj.(*aimv1alpha2.AIMService)
	if !ok || svc.Spec.Profile == nil || svc.Spec.Profile.Selector == nil ||
		svc.Spec.Profile.Selector.AimId == "" {
		return nil
	}
	return []string{svc.Spec.Profile.Selector.AimId}
}

func indexServiceModelImage(obj client.Object) []string {
	svc, ok := obj.(*aimv1alpha2.AIMService)
	if !ok || svc.Spec.Model == nil || svc.Spec.Model.Image == nil || *svc.Spec.Model.Image == "" {
		return nil
	}
	return []string{*svc.Spec.Model.Image}
}

func indexServiceResolvedProfile(obj client.Object) []string {
	svc, ok := obj.(*aimv1alpha2.AIMService)
	if !ok || svc.Status.ResolvedProfile == nil || svc.Status.ResolvedProfile.Name == "" {
		return nil
	}
	return []string{resolvedProfileKey(svc.Status.ResolvedProfile.Scope, svc.Status.ResolvedProfile.Name)}
}

// resolvedProfileKey includes the scope because a namespace profile and a
// cluster profile can have the same name.
func resolvedProfileKey(scope aimv1alpha1.AIMResolutionScope, name string) string {
	return string(scope) + "/" + name
}

func indexServiceResourceNodeMatch(obj client.Object) []string {
	svc, ok := obj.(*aimv1alpha2.AIMService)
	if !ok || svc.Spec.Resources == nil {
		return nil
	}
	return []string{serviceResourceNodeMatchIndexValue}
}

// indexServiceAdapterArtifacts indexes adapter dependencies.
func indexServiceAdapterArtifacts(obj client.Object) []string {
	svc, ok := obj.(*aimv1alpha2.AIMService)
	if !ok || len(svc.Spec.Adapters) == 0 {
		return nil
	}
	names := make([]string, 0, len(svc.Spec.Adapters))
	for _, adapter := range svc.Spec.Adapters {
		if adapter.Name != "" {
			names = append(names, adapter.Name)
		}
	}
	return names
}

// serviceResourceNodeChangePredicate fires only when data consumed by
// aimprofile.MatchNodes changes: accelerator/partition labels or allocatable
// resources. Create/delete events always matter because they change the set of
// candidate nodes. Routine Node heartbeat and unrelated metadata updates are
// ignored.
func serviceResourceNodeChangePredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc: func(e event.CreateEvent) bool {
			_, ok := e.Object.(*corev1.Node)
			return ok
		},
		DeleteFunc: func(e event.DeleteEvent) bool {
			_, ok := e.Object.(*corev1.Node)
			return ok
		},
		GenericFunc: func(_ event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldNode, oldOK := e.ObjectOld.(*corev1.Node)
			newNode, newOK := e.ObjectNew.(*corev1.Node)
			if !oldOK || !newOK {
				return false
			}
			return acceleratorNodeLabelsChanged(oldNode.Labels, newNode.Labels) ||
				!equality.Semantic.DeepEqual(oldNode.Status.Allocatable, newNode.Status.Allocatable)
		},
	}
}

func acceleratorNodeLabelsChanged(oldLabels, newLabels map[string]string) bool {
	for key, oldValue := range oldLabels {
		if !strings.HasPrefix(key, aimprofile.AcceleratorLabelPrefix) {
			continue
		}
		if newValue, exists := newLabels[key]; !exists || newValue != oldValue {
			return true
		}
	}
	for key, newValue := range newLabels {
		if !strings.HasPrefix(key, aimprofile.AcceleratorLabelPrefix) {
			continue
		}
		if oldValue, exists := oldLabels[key]; !exists || oldValue != newValue {
			return true
		}
	}
	return false
}

// findServicesForResourceNodeChange maps a cluster-scoped Node event to every
// profile-pipeline service carrying spec.resources. The field index keeps the
// fan-out proportional to services that actually perform service-specific node
// matching rather than to every AIMService in the cluster.
func findServicesForResourceNodeChange(c client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		switch obj.(type) {
		case *corev1.Node, *resourcev1.ResourceSlice, *resourcev1.DeviceClass:
		default:
			return nil
		}
		requests := map[types.NamespacedName]struct{}{}
		collectServicesByField(
			ctx,
			c,
			requests,
			ServiceResourceNodeMatchIndex,
			serviceResourceNodeMatchIndexValue,
			"",
		)
		return requestsFromSet(requests)
	}
}

// profileRelevantChangePredicate fires on events that can change the ISVC the
// AIMService builds from a profile:
//   - readiness (Status.Status),
//   - ObservedGeneration (the profile controller reprocessed a spec change),
//   - derived resources (Status.Resources feeds ISVC container resources),
//   - derived node affinity (Status.ResolvedNodeAffinity feeds ISVC affinity),
//   - provenance labels (role / source-model / origin) — selector-driven
//     services pick up new candidates whenever a profile's role flips
//     from `base` to `deployable` or its source-model changes,
//   - profile YAML contract annotation (service overlays inherit it from their
//     seed profile).
//
// ObservedGeneration alone is not a sufficient proxy: if the profile
// controller recomputes Resources or ResolvedNodeAffinity on node-label
// changes without a spec bump, Generation stays put. Comparing the derived
// fields semantically keeps the AIMService in sync without a full deep-equal
// on Status. Routine status sub-resource writes that don't move any of these
// fields are filtered out to prevent reconcile hot-loops.
func profileRelevantChangePredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(_ event.CreateEvent) bool { return true },
		DeleteFunc:  func(_ event.DeleteEvent) bool { return true },
		GenericFunc: func(_ event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			if e.ObjectOld.GetAnnotations()[profileyaml.AnnotationContract] !=
				e.ObjectNew.GetAnnotations()[profileyaml.AnnotationContract] {
				return true
			}
			oldStatus, oldGen, oldRes, oldAff := profileRelevantFields(e.ObjectOld)
			newStatus, newGen, newRes, newAff := profileRelevantFields(e.ObjectNew)
			if oldStatus != newStatus || oldGen != newGen {
				return true
			}
			if !equality.Semantic.DeepEqual(oldRes, newRes) {
				return true
			}
			if !equality.Semantic.DeepEqual(oldAff, newAff) {
				return true
			}
			oldCount, oldByAllocation := profileNodeCounts(e.ObjectOld)
			newCount, newByAllocation := profileNodeCounts(e.ObjectNew)
			if oldCount != newCount || !equality.Semantic.DeepEqual(oldByAllocation, newByAllocation) {
				return true
			}
			return provenanceLabelsChanged(e.ObjectOld.GetLabels(), e.ObjectNew.GetLabels())
		},
	}
}

// profileCacheRelevantChangePredicate fires when any field the AIMService
// consumes from the cache changes: high-level Status (Ready / Progressing /
// Failed), ObservedGeneration (the cache controller has reprocessed a spec
// change), the resolved Artifacts list (PVC names or mount points that feed
// the InferenceService volume mounts), and the Ready and error conditions and
// reconciliation-paused annotation that the service reports. A
// metadata.generation change fires only on a paused cache, whose status will
// not catch up to it. Cosmetic status writes that don't move any of these
// fields are filtered out to avoid reconcile hot-loops.
func profileCacheRelevantChangePredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(_ event.CreateEvent) bool { return true },
		DeleteFunc:  func(_ event.DeleteEvent) bool { return true },
		GenericFunc: func(_ event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldCache, oldOK := e.ObjectOld.(*aimv1alpha2.AIMProfileCache)
			newCache, newOK := e.ObjectNew.(*aimv1alpha2.AIMProfileCache)
			if !oldOK || !newOK {
				return true
			}
			if oldCache.Status.Status != newCache.Status.Status {
				return true
			}
			if oldCache.Status.ObservedGeneration != newCache.Status.ObservedGeneration {
				return true
			}
			paused := controllerutils.IsReconciliationPaused(newCache)
			if paused != controllerutils.IsReconciliationPaused(oldCache) ||
				(paused && oldCache.Generation != newCache.Generation) {
				return true
			}
			for _, conditionType := range append(profilecache.ErrorConditionTypes(), controllerutils.ConditionTypeReady) {
				if conditionChanged(oldCache.Status.Conditions, newCache.Status.Conditions, conditionType) {
					return true
				}
			}
			return !equality.Semantic.DeepEqual(oldCache.Status.Artifacts, newCache.Status.Artifacts)
		},
	}
}

// conditionChanged reports whether the condition's presence, status, reason or
// message differs. lastTransitionTime is ignored: services don't report it, and
// the framework rewrites it on every failed apply retry, which would hot-loop.
func conditionChanged(oldConds, newConds []metav1.Condition, conditionType string) bool {
	oldCond := meta.FindStatusCondition(oldConds, conditionType)
	newCond := meta.FindStatusCondition(newConds, conditionType)
	if oldCond == nil || newCond == nil {
		return (oldCond == nil) != (newCond == nil)
	}
	return oldCond.Status != newCond.Status || oldCond.Reason != newCond.Reason || oldCond.Message != newCond.Message
}

// modelRelevantChangePredicate fires when an AIMModel / AIMClusterModel's
// managedProfiles set, readiness or ProfilesAvailable condition changes —
// those are the signals that move the set of profiles a model-driven
// AIMService can resolve to, or the reason it reports when none match.
// Cosmetic status writes (e.g. observedGeneration nudges without a real
// change) are filtered.
func modelRelevantChangePredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(_ event.CreateEvent) bool { return true },
		DeleteFunc:  func(_ event.DeleteEvent) bool { return true },
		GenericFunc: func(_ event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldStatus, oldGen, oldManaged, oldProfiles := modelRelevantFields(e.ObjectOld)
			newStatus, newGen, newManaged, newProfiles := modelRelevantFields(e.ObjectNew)
			if oldStatus != newStatus || oldGen != newGen {
				return true
			}
			return !equality.Semantic.DeepEqual(oldManaged, newManaged) ||
				!equality.Semantic.DeepEqual(oldProfiles, newProfiles)
		},
	}
}

// profileRelevantFields extracts the four status fields the predicate cares
// about from either profile scope. Keeping it a single helper makes the
// namespaced and cluster-scoped watches behave identically.
func profileRelevantFields(obj client.Object) (
	status constants.AIMStatus,
	generation int64,
	resources *corev1.ResourceRequirements,
	affinity *corev1.NodeAffinity,
) {
	switch p := obj.(type) {
	case *aimv1alpha2.AIMProfile:
		return p.Status.Status, p.Status.ObservedGeneration, p.Status.Resources, p.Status.ResolvedNodeAffinity
	case *aimv1alpha2.AIMClusterProfile:
		return p.Status.Status, p.Status.ObservedGeneration, p.Status.Resources, p.Status.ResolvedNodeAffinity
	default:
		return "", 0, nil, nil
	}
}

// profileNodeCounts extracts the profile's matching-node counts. They can
// change while the profile stays Ready, for example when DRA nodes join a
// profile that already has device-plugin nodes, and services read them to
// check that nodes exist for their GPU allocation mode.
func profileNodeCounts(obj client.Object) (int32, *aimv1alpha2.AIMProfileMatchingNodes) {
	switch p := obj.(type) {
	case *aimv1alpha2.AIMProfile:
		return p.Status.MatchingNodes, p.Status.MatchingNodesByAllocation
	case *aimv1alpha2.AIMClusterProfile:
		return p.Status.MatchingNodes, p.Status.MatchingNodesByAllocation
	default:
		return 0, nil
	}
}

// modelRelevantFields extracts the model status fields the predicate cares
// about (status, observedGeneration, the managedProfiles summary and the
// ProfilesAvailable condition).
func modelRelevantFields(obj client.Object) (constants.AIMStatus, int64, any, *metav1.Condition) {
	var status *aimv1alpha1.AIMModelStatus
	switch m := obj.(type) {
	case *aimv1alpha2.AIMModel:
		status = &m.Status
	case *aimv1alpha2.AIMClusterModel:
		status = &m.Status
	default:
		return "", 0, nil, nil
	}
	return status.Status, status.ObservedGeneration, status.ManagedProfiles,
		meta.FindStatusCondition(status.Conditions, aimv1alpha1.AIMModelConditionProfilesAvailable)
}

// provenanceLabelsChanged returns true when any of the
// provenance labels (role / source-model[, -scope] / origin) flipped
// between the old and new object. The resolver filters by these labels, so
// any change can move a service from "matches" to "no match" or vice
// versa.
func provenanceLabelsChanged(oldLabels, newLabels map[string]string) bool {
	keys := []string{
		constants.LabelKeyProfileRole,
		constants.LabelKeyProfileOrigin,
		constants.LabelKeySourceModel,
		constants.LabelKeySourceModelScope,
	}
	for _, k := range keys {
		if oldLabels[k] != newLabels[k] {
			return true
		}
	}
	return false
}

func findServicesForProfile(c client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		profile, ok := obj.(*aimv1alpha2.AIMProfile)
		if !ok {
			return nil
		}
		// Overlay profiles are private to their owning service. Routing
		// the event to that single service short-circuits the fan-out
		// since no other service may select an overlay anyway.
		if serviceName := profile.Annotations[AnnotationOverlayService]; serviceName != "" {
			requests := map[types.NamespacedName]struct{}{}
			addProfileServiceRequest(
				ctx,
				c,
				requests,
				types.NamespacedName{Name: serviceName, Namespace: profile.Namespace},
			)
			return requestsFromSet(requests)
		}
		requests := map[types.NamespacedName]struct{}{}
		collectServicesByField(ctx, c, requests, aimv1alpha1.AIMServiceProfileIndexKey, profile.Name, profile.Namespace)
		collectServicesByField(ctx, c, requests, ServiceResolvedProfileIndex,
			resolvedProfileKey(aimv1alpha1.AIMResolutionScopeNamespace, profile.Name), profile.Namespace)
		if sourceModel := profile.Labels[constants.LabelKeySourceModel]; sourceModel != "" {
			collectServicesByField(ctx, c, requests, ServiceModelNameIndex, sourceModel, profile.Namespace)
			collectServicesByField(ctx, c, requests, ServiceSelectorModelRefIndex, sourceModel, profile.Namespace)
		}
		addSourceModelImageRequests(ctx, c, requests, profile.Labels, profile.Namespace, profile.Namespace)
		if profile.Spec.AimId != "" {
			collectServicesByField(ctx, c, requests, ServiceSelectorAimIdIndex, profile.Spec.AimId, profile.Namespace)
		}
		return requestsFromSet(requests)
	}
}

// addSourceModelImageRequests adds the services whose spec.model.image is
// the image of the profile's source model. A service without a resolved
// profile, for example one waiting for nodes for its allocation mode, is
// found only this way when the profile's node counts change, because its
// model does not change.
//
// profileNamespace is the namespace of a namespaced profile's source model;
// namespace == "" widens the service lookup to all namespaces.
func addSourceModelImageRequests(
	ctx context.Context,
	c client.Client,
	requests map[types.NamespacedName]struct{},
	profileLabels map[string]string,
	profileNamespace, namespace string,
) {
	name := profileLabels[constants.LabelKeySourceModel]
	if name == "" {
		return
	}
	var (
		model client.Object
		image *string
	)
	if profileLabels[constants.LabelKeySourceModelScope] == constants.LabelValueSourceModelScopeCluster || profileNamespace == "" {
		m := &aimv1alpha2.AIMClusterModel{}
		model, image = m, &m.Spec.Image
	} else {
		m := &aimv1alpha2.AIMModel{}
		model, image = m, &m.Spec.Image
	}
	if err := c.Get(ctx, types.NamespacedName{Name: name, Namespace: profileNamespace}, model); err != nil {
		if !isNotFoundLike(err) {
			log.FromContext(ctx).Error(err, "failed to fetch the source model for profile watch", "model", name)
		}
		return
	}
	collectServicesByField(ctx, c, requests, ServiceModelImageIndex, *image, namespace)
}

func findServicesForClusterProfile(c client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		profile, ok := obj.(*aimv1alpha2.AIMClusterProfile)
		if !ok {
			return nil
		}
		// Cluster profiles are visible from every namespace; fan-out
		// queries omit the InNamespace filter.
		requests := map[types.NamespacedName]struct{}{}
		collectServicesByField(ctx, c, requests, aimv1alpha1.AIMServiceProfileIndexKey, profile.Name, "")
		collectServicesByField(ctx, c, requests, ServiceResolvedProfileIndex,
			resolvedProfileKey(aimv1alpha1.AIMResolutionScopeCluster, profile.Name), "")
		if sourceModel := profile.Labels[constants.LabelKeySourceModel]; sourceModel != "" {
			collectServicesByField(ctx, c, requests, ServiceModelNameIndex, sourceModel, "")
			collectServicesByField(ctx, c, requests, ServiceSelectorModelRefIndex, sourceModel, "")
		}
		addSourceModelImageRequests(ctx, c, requests, profile.Labels, "", "")
		if profile.Spec.AimId != "" {
			collectServicesByField(ctx, c, requests, ServiceSelectorAimIdIndex, profile.Spec.AimId, "")
		}
		return requestsFromSet(requests)
	}
}

func findServicesForModel(c client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		model, ok := obj.(*aimv1alpha2.AIMModel)
		if !ok {
			return nil
		}
		requests := map[types.NamespacedName]struct{}{}
		collectServicesByField(ctx, c, requests, ServiceModelNameIndex, model.Name, model.Namespace)
		collectServicesByField(ctx, c, requests, ServiceSelectorModelRefIndex, model.Name, model.Namespace)
		// Image-shape quick-start services point at `spec.model.image`
		// directly. When the auto-created dedicated model becomes
		// Ready (or any user-authored model with the same image is
		// applied), re-queue every service that targets that image so
		// the resolver can clear `needsAutoModel` on the next pass.
		// Restricted to the model's own namespace because v1alpha2
		// auto-created models are namespace-scoped and only the
		// services in that namespace can resolve through them.
		if model.Spec.Image != "" {
			collectServicesByField(ctx, c, requests, ServiceModelImageIndex, model.Spec.Image, model.Namespace)
		}
		return requestsFromSet(requests)
	}
}

func findServicesForClusterModel(c client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		model, ok := obj.(*aimv1alpha2.AIMClusterModel)
		if !ok {
			return nil
		}
		// Cluster models can back services in any namespace.
		requests := map[types.NamespacedName]struct{}{}
		collectServicesByField(ctx, c, requests, ServiceModelNameIndex, model.Name, "")
		collectServicesByField(ctx, c, requests, ServiceSelectorModelRefIndex, model.Name, "")
		// Image-shape quick-start: cluster-scoped fan-out across all
		// namespaces so a globally-published AIMClusterModel reaches
		// every image-shape service that happens to match its image.
		if model.Spec.Image != "" {
			collectServicesByField(ctx, c, requests, ServiceModelImageIndex, model.Spec.Image, "")
		}
		return requestsFromSet(requests)
	}
}

func findServicesForRuntimeConfig(c client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		config, ok := obj.(*aimv1alpha1.AIMRuntimeConfig)
		if !ok {
			return nil
		}
		requests := map[types.NamespacedName]struct{}{}
		collectServicesForRuntimeConfig(ctx, c, requests, config.Name, config.Namespace)
		return requestsFromSet(requests)
	}
}

func findServicesForClusterRuntimeConfig(c client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		config, ok := obj.(*aimv1alpha1.AIMClusterRuntimeConfig)
		if !ok {
			return nil
		}
		// Cluster runtime configs merge into services in every namespace.
		requests := map[types.NamespacedName]struct{}{}
		collectServicesForRuntimeConfig(ctx, c, requests, config.Name, "")
		return requestsFromSet(requests)
	}
}

// collectServicesForRuntimeConfig adds the profile-pipeline services that name
// the runtime config, or name none, to requests. Services that name none read
// the default runtime config but are matched on every config name; runtime
// config edits are rare, so the extra reconciles are cheap.
//
// namespace == "" widens the lookup to all namespaces.
func collectServicesForRuntimeConfig(
	ctx context.Context,
	c client.Client,
	requests map[types.NamespacedName]struct{},
	configName, namespace string,
) {
	var opts []client.ListOption
	if namespace != "" {
		opts = append(opts, client.InNamespace(namespace))
	}
	var services aimv1alpha2.AIMServiceList
	if err := c.List(ctx, &services, opts...); err != nil {
		log.FromContext(ctx).Error(err, "failed to list AIMServices for runtime config",
			"config", configName, "namespace", namespace)
		return
	}
	for i := range services.Items {
		service := &services.Items[i]
		if service.Spec.Name == configName || service.Spec.Name == "" {
			requests[types.NamespacedName{Name: service.Name, Namespace: service.Namespace}] = struct{}{}
		}
	}
}

// adapterArtifactRelevantChangePredicate fires on adapter/model artifact events
// that can change a service's adapter staging or gating: type, overall status,
// adapterPath, canonical modelId, rank, the model's adapterDisk and
// adapterPersistentVolumeClaim, and the DependenciesReachable condition that
// service messages report. An adapter-enabled service adds a removed
// spec.adapterDisk back, so that removal must enqueue it too.
//
// spec.rank is mutable and feeds the resolved AIM_ADAPTER_MAX_RANK for static
// services, so a rank edit must enqueue consumers or the workload keeps serving
// with a stale ceiling until some unrelated event happens to requeue it.
func adapterArtifactRelevantChangePredicate() predicate.Predicate {
	return predicate.Funcs{
		CreateFunc:  func(_ event.CreateEvent) bool { return true },
		DeleteFunc:  func(_ event.DeleteEvent) bool { return true },
		GenericFunc: func(_ event.GenericEvent) bool { return false },
		UpdateFunc: func(e event.UpdateEvent) bool {
			oldA, ok1 := e.ObjectOld.(*aimv1alpha1.AIMArtifact)
			newA, ok2 := e.ObjectNew.(*aimv1alpha1.AIMArtifact)
			if !ok1 || !ok2 {
				return true
			}
			// Only adapter and model artifacts are relevant to adapter staging.
			if newA.Spec.Type != aimv1alpha1.ArtifactTypeAdapter && newA.Spec.Type != aimv1alpha1.ArtifactTypeModel {
				return false
			}
			return oldA.Status.Status != newA.Status.Status ||
				oldA.Spec.ModelID != newA.Spec.ModelID ||
				!ptr.Equal(oldA.Spec.Rank, newA.Spec.Rank) ||
				oldA.Status.AdapterPath != newA.Status.AdapterPath ||
				(oldA.Spec.AdapterDisk == nil) != (newA.Spec.AdapterDisk == nil) ||
				oldA.Status.AdapterPersistentVolumeClaim != newA.Status.AdapterPersistentVolumeClaim ||
				conditionChanged(oldA.Status.Conditions, newA.Status.Conditions, controllerutils.ConditionTypeDependenciesReachable)
		},
	}
}

// findServicesForAdapterArtifact fans an AIMArtifact event back to the services
// that serve it. For adapter artifacts, services referencing the adapter by
// name are enqueued directly. For model artifacts, the change is hopped through
// both the exact parent-name index and logical compatible-model-ID index, then
// to services, so a model gaining or replacing its adapter disk re-triggers
// staging in either compatibility mode. A model artifact also reaches the
// adapter-enabled services of the profile caches that resolved it.
func findServicesForAdapterArtifact(c client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		artifact, ok := obj.(*aimv1alpha1.AIMArtifact)
		if !ok {
			return nil
		}
		requests := map[types.NamespacedName]struct{}{}

		switch artifact.Spec.Type {
		case aimv1alpha1.ArtifactTypeAdapter:
			collectServicesByField(ctx, c, requests, aimv1alpha1.AIMServiceAdapterArtifactIndexKey, artifact.Name, artifact.Namespace)
		default:
			// A dynamic service with no declared adapters references no adapter
			// artifact, so it is reached through the profile caches that resolved
			// this model artifact.
			collectServicesForResolvedArtifact(ctx, c, requests, artifact)

			// Exact-binding adapters whose parent is this concrete artifact.
			var adapters aimv1alpha1.AIMArtifactList
			if err := c.List(ctx, &adapters,
				client.InNamespace(artifact.Namespace),
				client.MatchingFields{aimv1alpha1.ArtifactParentIndexKey: artifact.Name},
			); err != nil {
				log.FromContext(ctx).Error(err, "failed to list adapters for parent artifact",
					"parent", artifact.Name, "namespace", artifact.Namespace)
				return nil
			}
			for i := range adapters.Items {
				collectServicesByField(ctx, c, requests, aimv1alpha1.AIMServiceAdapterArtifactIndexKey, adapters.Items[i].Name, artifact.Namespace)
			}

			// Logical adapters compatible with this canonical model ID. A model
			// artifact name is deliberately not involved in this lookup.
			if artifact.Spec.ModelID != "" {
				adapters = aimv1alpha1.AIMArtifactList{}
				if err := c.List(ctx, &adapters,
					client.InNamespace(artifact.Namespace),
					client.MatchingFields{aimv1alpha1.ArtifactCompatibleModelIDIndexKey: artifact.Spec.ModelID},
				); err != nil {
					log.FromContext(ctx).Error(err, "failed to list adapters compatible with model artifact",
						"modelId", artifact.Spec.ModelID, "namespace", artifact.Namespace)
					return requestsFromSet(requests)
				}
				for i := range adapters.Items {
					collectServicesByField(ctx, c, requests, aimv1alpha1.AIMServiceAdapterArtifactIndexKey, adapters.Items[i].Name, artifact.Namespace)
				}
			}
		}

		return requestsFromSet(requests)
	}
}

// collectServicesForResolvedArtifact adds the adapter-enabled services of every
// profile cache whose status.artifacts lists the given model artifact. The field
// index it queries is registered by the AIMProfileCache controller
// (aimprofilecache_controller.go), which shares this manager's cache.
func collectServicesForResolvedArtifact(
	ctx context.Context,
	c client.Client,
	requests map[types.NamespacedName]struct{},
	artifact *aimv1alpha1.AIMArtifact,
) {
	logger := log.FromContext(ctx)
	var caches aimv1alpha2.AIMProfileCacheList
	if err := c.List(ctx, &caches,
		client.InNamespace(artifact.Namespace),
		client.MatchingFields{aimv1alpha2.ProfileCacheArtifactNameIndexKey: artifact.Name},
	); err != nil {
		logger.Error(err, "failed to list profile caches for model artifact",
			"artifact", artifact.Name, "namespace", artifact.Namespace)
		return
	}
	servicesForCache := findServicesForProfileCache(c)
	for i := range caches.Items {
		for _, request := range servicesForCache(ctx, &caches.Items[i]) {
			if _, seen := requests[request.NamespacedName]; seen {
				continue
			}
			var service aimv1alpha2.AIMService
			if err := c.Get(ctx, request.NamespacedName, &service); err != nil {
				if !isNotFoundLike(err) {
					logger.Error(err, "failed to get service for model artifact fan-out",
						"service", request.NamespacedName, "artifact", artifact.Name)
				}
				continue
			}
			if service.Spec.AdaptersEnabled() {
				requests[request.NamespacedName] = struct{}{}
			}
		}
	}
}

func findServicesForProfileCache(c client.Client) handler.MapFunc {
	return func(ctx context.Context, obj client.Object) []reconcile.Request {
		cache, ok := obj.(*aimv1alpha2.AIMProfileCache)
		if !ok {
			return nil
		}
		requests := map[types.NamespacedName]struct{}{}

		// Name-driven services: `spec.profile.name == cache.Spec.ProfileName`.
		collectServicesByField(ctx, c, requests, aimv1alpha1.AIMServiceProfileIndexKey, cache.Spec.ProfileName, cache.Namespace)

		// Services that already resolved this profile, whatever their spec
		// shape. This also covers every consumer of a Shared cache.
		collectServicesByField(ctx, c, requests, ServiceResolvedProfileIndex,
			resolvedProfileKey(cache.Spec.ProfileScope, cache.Spec.ProfileName), cache.Namespace)

		// Model-driven services: the cache feeds a resolved AIMProfile;
		// look up that profile's source-model label / aimId / overlay
		// annotation so model-shape services (`spec.model.name` or
		// `spec.profile.selector.modelRef.name` / `selector.aimId`) are
		// re-queued too. Without this fan-out the service controller would
		// only see the cache's initial empty Status (no `Status.Status`
		// field set yet) and never re-reconcile when the cache becomes
		// Ready, leaving the AIMService stuck Progressing.
		logger := log.FromContext(ctx).WithName("aimservice-watches")
		if cache.Spec.ProfileScope == aimv1alpha1.AIMResolutionScopeCluster {
			var clusterProfile aimv1alpha2.AIMClusterProfile
			err := c.Get(ctx, types.NamespacedName{Name: cache.Spec.ProfileName}, &clusterProfile)
			switch {
			case err == nil:
				addModelDrivenRequests(ctx, c, requests, clusterProfile.Labels, clusterProfile.Spec.AimId, clusterProfile.Annotations, cache.Namespace)
			case isNotFoundLike(err):
				// Profile may not yet be cached or has been GC'd — skip silently.
			default:
				// Promote unexpected errors to Info so operators have a
				// breadcrumb when the model-driven fan-out goes quiet.
				// We still continue with the partial request set so
				// name-driven services aren't blocked.
				logger.Info("failed to fetch cluster profile for cache fan-out",
					"profile", cache.Spec.ProfileName, "error", err.Error())
			}
		} else {
			var profile aimv1alpha2.AIMProfile
			err := c.Get(ctx, types.NamespacedName{Name: cache.Spec.ProfileName, Namespace: cache.Namespace}, &profile)
			switch {
			case err == nil:
				addModelDrivenRequests(ctx, c, requests, profile.Labels, profile.Spec.AimId, profile.Annotations, cache.Namespace)
			case isNotFoundLike(err):
				// Profile not in cache yet — skip silently.
			default:
				logger.Info("failed to fetch namespace profile for cache fan-out",
					"profile", cache.Spec.ProfileName, "namespace", cache.Namespace, "error", err.Error())
			}
		}

		return requestsFromSet(requests)
	}
}

// addModelDrivenRequests fans an AIMProfile / AIMClusterProfile event back
// into model-shape AIMServices via their source-model, selector.modelRef,
// and selector.aimId indices, plus the dedicated-overlay annotation.
// Restricting fan-out to `namespace` is correct for both namespace profiles
// (their cache is in the same namespace) and namespace services consuming
// cluster profiles (which the AIMProfileCache lives next to).
func addModelDrivenRequests(
	ctx context.Context,
	c client.Client,
	requests map[types.NamespacedName]struct{},
	profileLabels map[string]string,
	aimID string,
	annotations map[string]string,
	namespace string,
) {
	if sourceModel := profileLabels[constants.LabelKeySourceModel]; sourceModel != "" {
		collectServicesByField(ctx, c, requests, ServiceModelNameIndex, sourceModel, namespace)
		collectServicesByField(ctx, c, requests, ServiceSelectorModelRefIndex, sourceModel, namespace)
	}
	if aimID != "" {
		collectServicesByField(ctx, c, requests, ServiceSelectorAimIdIndex, aimID, namespace)
	}
	if serviceName := annotations[AnnotationOverlayService]; serviceName != "" {
		addProfileServiceRequest(
			ctx,
			c,
			requests,
			types.NamespacedName{Name: serviceName, Namespace: namespace},
		)
	}
}

func addProfileServiceRequest(
	ctx context.Context,
	c client.Client,
	requests map[types.NamespacedName]struct{},
	key types.NamespacedName,
) {
	var service aimv1alpha2.AIMService
	if err := c.Get(ctx, key, &service); err != nil {
		if !isNotFoundLike(err) {
			log.FromContext(ctx).Error(err, "failed to fetch AIMService for profile watch", "service", key)
		}
		return
	}
	requests[key] = struct{}{}
}

// collectServicesByField runs a field-indexed list against the controller-
// runtime cache and merges the resulting reconcile requests into the given
// set. Lookup errors are logged but do not abort the fan-out; the watch
// loop will retry on the next event.
//
// namespace == "" widens the lookup to all namespaces, which is the right
// semantic for cluster-scoped sources (AIMClusterProfile, AIMClusterModel)
// whose changes can affect services in any namespace.
func collectServicesByField(
	ctx context.Context,
	c client.Client,
	requests map[types.NamespacedName]struct{},
	indexKey, value, namespace string,
) {
	if value == "" {
		return
	}
	opts := []client.ListOption{client.MatchingFields{indexKey: value}}
	if namespace != "" {
		opts = append(opts, client.InNamespace(namespace))
	}
	var services aimv1alpha2.AIMServiceList
	if err := c.List(ctx, &services, opts...); err != nil {
		log.FromContext(ctx).Error(err, "failed to list AIMServices",
			"indexKey", indexKey, "value", value, "namespace", namespace)
		return
	}
	for i := range services.Items {
		service := &services.Items[i]
		requests[types.NamespacedName{Name: service.Name, Namespace: service.Namespace}] = struct{}{}
	}
}

func requestsFromSet(set map[types.NamespacedName]struct{}) []reconcile.Request {
	out := make([]reconcile.Request, 0, len(set))
	for nn := range set {
		out = append(out, reconcile.Request{NamespacedName: nn})
	}
	return out
}
