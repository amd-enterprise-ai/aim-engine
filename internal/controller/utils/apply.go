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

package controllerutils

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
)

const coreConfigMapKind = "ConfigMap"

// ApplyDesiredState applies the desired set of objects via Server-Side Apply (SSA).
// Objects are applied in deterministic order: by GVK, then namespace, then name.
// If owner is provided, owner references will be set on all objects before applying.
func ApplyDesiredState(
	ctx context.Context,
	k8sClient client.Client,
	fieldOwner string,
	scheme *runtime.Scheme,
	desired []client.Object,
	owner client.Object,
) error {
	return applyDesiredState(ctx, k8sClient, fieldOwner, scheme, desired, owner, false, false)
}

// ApplyDesiredStateWithForce behaves like ApplyDesiredState but applies each
// object with ForceOwnership, so the field manager reasserts ownership of any
// of its fields another manager has touched. Use for objects AIM Engine is
// authoritative over — e.g. projected runtimes named under the reserved aim-
// prefix, which cannot collide with hand-authored objects.
func ApplyDesiredStateWithForce(
	ctx context.Context,
	k8sClient client.Client,
	fieldOwner string,
	scheme *runtime.Scheme,
	desired []client.Object,
	owner client.Object,
) error {
	return applyDesiredState(ctx, k8sClient, fieldOwner, scheme, desired, owner, true, false)
}

// ApplyDesiredStateWithForceFailFast applies authoritative projection batches.
// ConfigMaps are applied before other force-owned objects and the first failure
// stops the batch. This prevents initial publication of a projected runtime
// whose required ConfigMap was not created. Updates remain eventually
// consistent because Kubernetes does not transact across objects.
func ApplyDesiredStateWithForceFailFast(
	ctx context.Context,
	k8sClient client.Client,
	fieldOwner string,
	scheme *runtime.Scheme,
	desired []client.Object,
	owner client.Object,
) error {
	return applyDesiredState(ctx, k8sClient, fieldOwner, scheme, desired, owner, true, true)
}

// applyAs force-applies the objects of each field manager as an ordered,
// fail-fast batch without owner references. See PlanResult.ApplyAs.
func applyAs(ctx context.Context, k8sClient client.Client, scheme *runtime.Scheme, desired []FieldManagerApply) error {
	var managers []string
	byManager := map[string][]client.Object{}
	for _, item := range desired {
		if _, ok := byManager[item.FieldManager]; !ok {
			managers = append(managers, item.FieldManager)
		}
		byManager[item.FieldManager] = append(byManager[item.FieldManager], item.Object)
	}
	for _, manager := range managers {
		if err := applyDesiredState(ctx, k8sClient, manager, scheme, byManager[manager], nil, true, true); err != nil {
			return err
		}
	}
	return nil
}

// ReleaseFieldManager gives up the fields fieldManager owns through
// Server-Side Apply on each object, by applying the object's identity alone
// under fieldManager. The API server then removes the fields no other manager
// owns. objects must carry their current managed fields, as after an apply;
// objects without an Apply entry of fieldManager are skipped. The UID makes
// the release fail instead of creating an object that was deleted meanwhile.
func ReleaseFieldManager(
	ctx context.Context,
	k8sClient client.Client,
	scheme *runtime.Scheme,
	fieldManager string,
	objects []client.Object,
) error {
	for _, obj := range objects {
		if !appliedBy(obj, fieldManager) {
			continue
		}
		gvk, err := apiutil.GVKForObject(obj, scheme)
		if err != nil {
			return fmt.Errorf("failed to get GVK: %w", err)
		}
		release := &unstructured.Unstructured{}
		release.SetGroupVersionKind(gvk)
		release.SetNamespace(obj.GetNamespace())
		release.SetName(obj.GetName())
		release.SetUID(obj.GetUID())
		if err := k8sClient.Patch(ctx, release, client.Apply, client.FieldOwner(fieldManager)); err != nil {
			return fmt.Errorf("failed to release the fields of %s on %s %s/%s: %w",
				fieldManager, gvk.Kind, obj.GetNamespace(), obj.GetName(), err)
		}
	}
	return nil
}

func appliedBy(obj client.Object, fieldManager string) bool {
	for _, entry := range obj.GetManagedFields() {
		if entry.Manager == fieldManager && entry.Operation == metav1.ManagedFieldsOperationApply {
			return true
		}
	}
	return false
}

// ApplyFieldsState force-applies each partial object under
// "<fieldOwner>-<FieldManagerSuffix>", without owner references, and records
// each successful apply's event. See PlanResult.ApplyFields.
func ApplyFieldsState(
	ctx context.Context,
	k8sClient client.Client,
	recorder record.EventRecorder,
	fieldOwner string,
	scheme *runtime.Scheme,
	desired []FieldApply,
) error {
	var applyErrs []error
	for _, fa := range desired {
		manager := fieldOwner + "-" + fa.FieldManagerSuffix
		if err := applyDesiredState(ctx, k8sClient, manager, scheme, []client.Object{fa.Object}, nil, true, false); err != nil {
			applyErrs = append(applyErrs, err)
			continue
		}
		if fa.Event != nil && recorder != nil {
			recorder.Event(fa.Event.Target, corev1.EventTypeNormal, fa.Event.Reason, fa.Event.Message)
		}
	}
	return errors.Join(applyErrs...)
}

// CreateDesiredState creates owned objects atomically and never updates an
// existing object. It is reserved for deterministic names where AlreadyExists
// is a collision signal that the next reconciliation must re-observe.
func CreateDesiredState(
	ctx context.Context,
	k8sClient client.Client,
	scheme *runtime.Scheme,
	desired []client.Object,
	owner client.Object,
) error {
	if len(desired) == 0 {
		return nil
	}
	for _, obj := range desired {
		if err := stampGVK(obj, scheme); err != nil {
			return fmt.Errorf("failed to stamp GVK: %w", err)
		}
	}
	if owner != nil {
		if err := stampGVK(owner, scheme); err != nil {
			return fmt.Errorf("failed to stamp GVK on owner: %w", err)
		}
		for _, obj := range desired {
			if err := setOwnerReference(owner, obj, scheme); err != nil {
				return fmt.Errorf("failed to set owner reference: %w", err)
			}
		}
	}
	for _, obj := range sortObjects(desired) {
		gvk := obj.GetObjectKind().GroupVersionKind()
		key := client.ObjectKeyFromObject(obj)
		if err := k8sClient.Create(ctx, obj); err != nil {
			return fmt.Errorf(
				"failed to create %s %s/%s: %w",
				gvk.Kind,
				key.Namespace,
				key.Name,
				err,
			)
		}
	}
	return nil
}

func applyDesiredState(
	ctx context.Context,
	k8sClient client.Client,
	fieldOwner string,
	scheme *runtime.Scheme,
	desired []client.Object,
	owner client.Object,
	force bool,
	orderedFailFast bool,
) error {
	if len(desired) == 0 {
		return nil
	}

	// Ensure all objects have GVK set
	for _, obj := range desired {
		if err := stampGVK(obj, scheme); err != nil {
			return fmt.Errorf("failed to stamp GVK: %w", err)
		}
	}

	// Set owner references if owner is provided
	if owner != nil {
		// Ensure owner has GVK set
		if err := stampGVK(owner, scheme); err != nil {
			return fmt.Errorf("failed to stamp GVK on owner: %w", err)
		}

		for _, obj := range desired {
			if err := preserveExistingOwnerSemantics(ctx, k8sClient, owner, obj); err != nil {
				key := client.ObjectKeyFromObject(obj)
				return fmt.Errorf(
					"failed to preserve existing owner semantics for %s/%s: %w",
					key.Namespace,
					key.Name,
					err,
				)
			}
			if err := setOwnerReference(owner, obj, scheme); err != nil {
				return fmt.Errorf("failed to set owner reference: %w", err)
			}
		}
	}

	// Sort deterministically. Force-owned projection batches put their
	// ConfigMaps first so a failed prerequisite prevents runtime publication.
	sorted := sortObjects(desired)
	if orderedFailFast {
		sort.SliceStable(sorted, func(i, j int) bool {
			iGVK := sorted[i].GetObjectKind().GroupVersionKind()
			jGVK := sorted[j].GetObjectKind().GroupVersionKind()
			iConfigMap := iGVK.Group == "" && iGVK.Kind == coreConfigMapKind
			jConfigMap := jGVK.Group == "" && jGVK.Kind == coreConfigMapKind
			return iConfigMap && !jConfigMap
		})
	}

	// Apply each object via SSA. Standard batches accumulate errors so one
	// transient conflict does not hide a sibling's misconfiguration. Ordered
	// projection batches fail fast to preserve their prerequisite ordering.
	// Use Server-Side Apply (SSA) to create/update desired objects.
	// The FieldOwner parameter ensures this controller owns only the fields it manages.
	// Without ForceOwnership, SSA cooperates with kubectl and other controllers:
	// if another manager has changed fields, this apply only updates fields owned
	// by this controller's field manager. With ForceOwnership, this manager takes
	// over conflicting fields to reassert drift on objects we are authoritative over.
	patchOpts := []client.PatchOption{client.FieldOwner(fieldOwner)}
	if force {
		patchOpts = append(patchOpts, client.ForceOwnership)
	}

	var applyErrs []error
	for _, obj := range sorted {
		gvk := obj.GetObjectKind().GroupVersionKind()
		key := client.ObjectKeyFromObject(obj)
		if err := k8sClient.Patch(
			ctx,
			obj,
			client.Apply,
			patchOpts...,
		); err != nil {
			applyErr := fmt.Errorf("failed to apply %s %s/%s: %w", gvk.Kind, key.Namespace, key.Name, err)
			if orderedFailFast {
				return applyErr
			}
			applyErrs = append(applyErrs, applyErr)
		}
	}
	if len(applyErrs) == 1 {
		return applyErrs[0]
	}
	if len(applyErrs) > 1 {
		return fmt.Errorf("%d apply errors: %w", len(applyErrs), errors.Join(applyErrs...))
	}

	return nil
}

func preserveExistingOwnerSemantics(
	ctx context.Context,
	k8sClient client.Client,
	owner client.Object,
	desired client.Object,
) error {
	current := &unstructured.Unstructured{}
	current.SetGroupVersionKind(desired.GetObjectKind().GroupVersionKind())
	if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(desired), current); err != nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}

	for _, currentRef := range current.GetOwnerReferences() {
		if currentRef.UID != owner.GetUID() {
			continue
		}

		desiredRefs := desired.GetOwnerReferences()
		for i := range desiredRefs {
			if desiredRefs[i].UID != owner.GetUID() {
				continue
			}
			desiredRefs[i].Controller = currentRef.Controller
			desiredRefs[i].BlockOwnerDeletion = currentRef.BlockOwnerDeletion
			desired.SetOwnerReferences(desiredRefs)
			return nil
		}

		desired.SetOwnerReferences(append(desiredRefs, currentRef))
		return nil
	}

	return nil
}

// stampGVK ensures the object has its GVK set from the scheme
func stampGVK(obj client.Object, scheme *runtime.Scheme) error {
	gvks, _, err := scheme.ObjectKinds(obj)
	if err != nil {
		return fmt.Errorf("cannot find GVK for %T: %w", obj, err)
	}
	if len(gvks) == 0 {
		return fmt.Errorf("no GVK registered for %T", obj)
	}
	obj.GetObjectKind().SetGroupVersionKind(gvks[0])
	return nil
}

// setOwnerReference sets an owner reference on the object.
// The owner and object must both have GVK set before calling this function.
func setOwnerReference(owner, obj client.Object, _ *runtime.Scheme) error {
	ownerGVK := canonicalOwnerGVK(owner.GetObjectKind().GroupVersionKind())
	if ownerGVK.Empty() {
		return fmt.Errorf("owner GVK is not set")
	}

	objGVK := obj.GetObjectKind().GroupVersionKind()
	if objGVK.Empty() {
		return fmt.Errorf("object GVK is not set")
	}

	// Create owner reference
	ownerRef := metav1.OwnerReference{
		APIVersion:         ownerGVK.GroupVersion().String(),
		Kind:               ownerGVK.Kind,
		Name:               owner.GetName(),
		UID:                owner.GetUID(),
		Controller:         ptr.To(true),
		BlockOwnerDeletion: ptr.To(true),
	}

	// Get current owner references and append
	ownerRefs := obj.GetOwnerReferences()

	// Check if this owner reference already exists (by UID)
	found := false
	for i := range ownerRefs {
		if ownerRefs[i].UID == ownerRef.UID {
			// Preserve ownership and deletion semantics while converging the
			// GVK. Promoting a secondary owner here could conflict with the
			// object's controller or change garbage-collection behavior.
			ownerRef.Controller = ownerRefs[i].Controller
			ownerRef.BlockOwnerDeletion = ownerRefs[i].BlockOwnerDeletion
			ownerRefs[i] = ownerRef
			found = true
			break
		}
	}

	if !found {
		ownerRefs = append(ownerRefs, ownerRef)
	}

	obj.SetOwnerReferences(ownerRefs)
	return nil
}

// canonicalOwnerGVK rewrites a v1alpha1 owner reference to v1alpha2 for
// AIMService, AIMModel, AIMClusterModel, AIMArtifact, AIMRuntimeConfig,
// AIMClusterRuntimeConfig and AIMClusterModelSource. Other kinds and groups
// are left unchanged.
func canonicalOwnerGVK(ownerGVK schema.GroupVersionKind) schema.GroupVersionKind {
	if ownerGVK.Group != "aim.eai.amd.com" || ownerGVK.Version != "v1alpha1" {
		return ownerGVK
	}
	switch ownerGVK.Kind {
	case "AIMService", "AIMModel", "AIMClusterModel",
		"AIMArtifact", "AIMRuntimeConfig", "AIMClusterRuntimeConfig", "AIMClusterModelSource":
		ownerGVK.Version = "v1alpha2"
	}
	return ownerGVK
}

// RewriteV1alpha1OwnerReference patches the owner reference on child whose UID
// is ownerUID, when that reference is aim.eai.amd.com/v1alpha1 and its kind is
// one canonicalOwnerGVK rewrites. The reference's APIVersion becomes the
// version canonicalOwnerGVK returns. Controller, blockOwnerDeletion, and every
// other reference are left unchanged. It does not call the API when nothing
// needs rewriting. A child deleted since it was read has nothing left to
// rewrite, so NotFound returns nil.
//
// Remove this in the release that deletes the v1alpha1 entries.
func RewriteV1alpha1OwnerReference(ctx context.Context, c client.Client, child client.Object, ownerUID types.UID) error {
	current := child.GetOwnerReferences()
	rewritten := append([]metav1.OwnerReference(nil), current...)
	changed := false
	for i := range rewritten {
		if rewritten[i].UID != ownerUID {
			continue
		}
		gv, err := schema.ParseGroupVersion(rewritten[i].APIVersion)
		if err != nil {
			continue
		}
		canonical := canonicalOwnerGVK(gv.WithKind(rewritten[i].Kind))
		apiVersion := canonical.GroupVersion().String()
		if apiVersion == rewritten[i].APIVersion {
			continue
		}
		rewritten[i].APIVersion = apiVersion
		changed = true
	}
	if !changed {
		return nil
	}

	base := child.DeepCopyObject().(client.Object)
	child.SetOwnerReferences(rewritten)
	patch := client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})
	if err := c.Patch(ctx, child, patch); err != nil {
		child.SetOwnerReferences(current)
		if apierrors.IsNotFound(err) {
			return nil
		}
		return fmt.Errorf("rewrite v1alpha1 owner reference on %s: %w", client.ObjectKeyFromObject(child), err)
	}
	return nil
}

// sortObjects returns objects sorted by GVK, namespace, name for determinism
func sortObjects(objects []client.Object) []client.Object {
	sorted := make([]client.Object, len(objects))
	copy(sorted, objects)

	sort.Slice(sorted, func(i, j int) bool {
		objI := sorted[i]
		objJ := sorted[j]

		gvkI := objI.GetObjectKind().GroupVersionKind().String()
		gvkJ := objJ.GetObjectKind().GroupVersionKind().String()

		if gvkI != gvkJ {
			return gvkI < gvkJ
		}

		nsI := objI.GetNamespace()
		nsJ := objJ.GetNamespace()

		if nsI != nsJ {
			return nsI < nsJ
		}

		return objI.GetName() < objJ.GetName()
	})

	return sorted
}

func PropagateLabelsForResult(parent client.Object, planResult *PlanResult, config *LabelPropagationSettings) {
	for _, obj := range planResult.toCreate {
		if _, skip := planResult.labelPropagationSkips[obj]; skip {
			continue
		}
		PropagateLabels(parent, obj, config)
	}
	for _, obj := range planResult.toApply {
		if _, skip := planResult.labelPropagationSkips[obj]; skip {
			continue
		}
		PropagateLabels(parent, obj, config)
	}
	for _, obj := range planResult.toApplyWithoutOwnerRef {
		if _, skip := planResult.labelPropagationSkips[obj]; skip {
			continue
		}
		PropagateLabels(parent, obj, config)
	}
	for _, item := range planResult.toApplyAs {
		if _, skip := planResult.labelPropagationSkips[item.Object]; skip {
			continue
		}
		PropagateLabels(parent, item.Object, config)
	}
	for _, obj := range planResult.toApplyWithForce {
		if _, skip := planResult.labelPropagationSkips[obj]; skip {
			continue
		}
		PropagateLabels(parent, obj, config)
	}
	for _, item := range planResult.toApplyWithForceBestEffort {
		if _, skip := planResult.labelPropagationSkips[item.obj]; skip {
			continue
		}
		PropagateLabels(parent, item.obj, config)
	}
}

// ApplyControllerLabelsToResult adds controller-specific labels to all resources in the PlanResult.
// These labels are added to both the resource metadata and to Job pod templates (if applicable).
// Labels are merged with existing labels - existing labels are not overwritten.
func ApplyControllerLabelsToResult(planResult *PlanResult, labels map[string]string) {
	for _, obj := range planResult.toCreate {
		applyControllerLabels(obj, labels)
	}
	for _, obj := range planResult.toApply {
		applyControllerLabels(obj, labels)
	}
	for _, obj := range planResult.toApplyWithoutOwnerRef {
		applyControllerLabels(obj, labels)
	}
	for _, item := range planResult.toApplyAs {
		applyControllerLabels(item.Object, labels)
	}
	for _, obj := range planResult.toApplyWithForce {
		applyControllerLabels(obj, labels)
	}
	for _, item := range planResult.toApplyWithForceBestEffort {
		applyControllerLabels(item.obj, labels)
	}
}

// PrepareOwnedObject gives obj the labels and owner reference the pipeline adds
// before the named controller applies obj for owner: the propagated owner
// labels, the controller labels and a controller owner reference. A client that
// creates such an object before the controller does must prepare it here, so
// that the controller's later server-side apply finds nothing to change.
func PrepareOwnedObject(
	owner, obj client.Object,
	controllerName string,
	propagation *LabelPropagationSettings,
	scheme *runtime.Scheme,
) error {
	PropagateLabels(owner, obj, propagation)
	applyControllerLabels(obj, ControllerLabels(controllerName, owner.GetName()))
	if err := stampGVK(obj, scheme); err != nil {
		return fmt.Errorf("failed to stamp GVK: %w", err)
	}
	if err := stampGVK(owner, scheme); err != nil {
		return fmt.Errorf("failed to stamp GVK on owner: %w", err)
	}
	return setOwnerReference(owner, obj, scheme)
}

// RemoveExcludedLabelsFromResult removes labels excluded for individual planned
// objects after generic propagation and controller-label stamping have run.
func RemoveExcludedLabelsFromResult(planResult *PlanResult) {
	for obj, labels := range planResult.labelExclusions {
		objLabels := obj.GetLabels()
		for label := range labels {
			delete(objLabels, label)
		}
		obj.SetLabels(objLabels)

		if job, ok := obj.(*batchv1.Job); ok {
			for label := range labels {
				delete(job.Spec.Template.Labels, label)
			}
		}
	}
}

// applyControllerLabels adds the provided labels to the object's metadata.
// For Jobs, custom domain labels (not app.kubernetes.io/managed-by) are also added to the pod template spec.
// This is because pods are managed by the Job controller, not by our custom controller.
// Existing labels are preserved (not overwritten).
func applyControllerLabels(obj client.Object, labels map[string]string) {
	if len(labels) == 0 {
		return
	}

	// Get or initialize object labels
	objLabels := obj.GetLabels()
	if objLabels == nil {
		objLabels = make(map[string]string)
	}

	// Add new labels (don't overwrite existing ones)
	for key, value := range labels {
		if _, exists := objLabels[key]; !exists {
			objLabels[key] = value
		}
	}

	obj.SetLabels(objLabels)

	// Special handling for Jobs: propagate custom domain labels to PodTemplateSpec,
	// but NOT app.kubernetes.io/managed-by since pods are managed by the Job controller.
	if job, ok := obj.(*batchv1.Job); ok {
		if job.Spec.Template.Labels == nil {
			job.Spec.Template.Labels = make(map[string]string)
		}
		for key, value := range labels {
			// Skip app.kubernetes.io/managed-by for pods - they're managed by Job controller
			if key == "app.kubernetes.io/managed-by" {
				continue
			}
			// Only add if not already present in pod template
			if _, exists := job.Spec.Template.Labels[key]; !exists {
				job.Spec.Template.Labels[key] = value
			}
		}
	}
}

// PropagateLabels propagates labels from a parent resource to a child resource.
// AIM system labels (aim.eai.amd.com/*) are always propagated to maintain traceability
// across the resource hierarchy. User-defined labels are propagated based on the
// runtime config's label propagation settings.
//
// Parameters:
//   - parent: The source resource whose labels should be propagated
//   - child: The target resource that will receive the propagated labels
//   - config: The runtime config common spec containing label propagation settings
//
// The function does nothing if the parent has no labels.
// The child's existing labels are preserved and only new labels are added.
//
// Special handling for Jobs: Labels are also propagated to the PodTemplateSpec.
func PropagateLabels(parent, child client.Object, config *LabelPropagationSettings) {
	parentLabels := parent.GetLabels()
	if len(parentLabels) == 0 {
		return
	}

	// Initialize child labels if nil
	childLabels := child.GetLabels()
	if childLabels == nil {
		childLabels = make(map[string]string)
	}

	// Collect labels to propagate
	labelsToPropagate := make(map[string]string)

	// Check if user-defined label propagation is enabled
	userPropagationEnabled := config != nil && config.Enabled && len(config.Match) > 0

	// Iterate through parent labels and collect ones to propagate
	for key, value := range parentLabels {
		// Skip if child already has this label
		if _, exists := childLabels[key]; exists {
			continue
		}

		// Always propagate AIM system labels for traceability across the resource hierarchy
		if strings.HasPrefix(key, constants.AimLabelDomain+"/") {
			childLabels[key] = value
			labelsToPropagate[key] = value
			continue
		}

		// Propagate labels matching user-defined patterns if enabled
		if userPropagationEnabled && matchesAnyPattern(key, config.Match) {
			childLabels[key] = value
			labelsToPropagate[key] = value
		}
	}

	child.SetLabels(childLabels)

	// Special handling for Jobs: also propagate to PodTemplateSpec
	if job, ok := child.(*batchv1.Job); ok && len(labelsToPropagate) > 0 {
		if job.Spec.Template.Labels == nil {
			job.Spec.Template.Labels = make(map[string]string)
		}
		for key, value := range labelsToPropagate {
			// Only add if not already present in pod template
			if _, exists := job.Spec.Template.Labels[key]; !exists {
				job.Spec.Template.Labels[key] = value
			}
		}
	}
}

// matchesAnyPattern checks if a label key matches any of the provided patterns.
// Patterns support wildcards using filepath.Match semantics (e.g., "org.my/*", "team-*").
func matchesAnyPattern(key string, patterns []string) bool {
	for _, pattern := range patterns {
		// filepath.Match supports * and ? wildcards
		matched, err := filepath.Match(pattern, key)
		if err != nil {
			// Invalid pattern, skip it
			continue
		}
		if matched {
			return true
		}
	}
	return false
}
