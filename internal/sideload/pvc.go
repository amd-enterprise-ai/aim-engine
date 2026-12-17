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

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimartifact"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimruntimeconfig"
)

// annotationDefaultStorageClass marks the cluster's default StorageClass.
const annotationDefaultStorageClass = "storageclass.kubernetes.io/is-default-class"

// BuildCachePvc builds the cache PVC of a sideloaded artifact exactly as the
// AIMArtifact controller applies it: the same name, size, storage class,
// labels and owner reference. The artifact must have its UID, which the PVC
// name is derived from.
func BuildCachePvc(
	artifact *aimv1alpha2.AIMArtifact,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
	scheme *runtime.Scheme,
) (*corev1.PersistentVolumeClaim, error) {
	if artifact.UID == "" {
		return nil, fmt.Errorf("AIMArtifact %s/%s has no UID yet", artifact.Namespace, artifact.Name)
	}
	pvc := aimartifact.BuildDesiredCachePvc(asV1alpha1(artifact), runtimeConfig, artifact.Spec.Size.Value())
	err := controllerutils.PrepareOwnedObject(
		artifact.DeepCopy(),
		pvc,
		aimartifact.ControllerName,
		aimruntimeconfig.GetLabelPropagationSettings(runtimeConfig),
		scheme,
	)
	if err != nil {
		return nil, fmt.Errorf("prepare cache PVC: %w", err)
	}
	return pvc, nil
}

// CreateOrFetchCachePvc creates pvc, or returns the existing PVC if an earlier
// run created it. It refuses an existing PVC owned by anything else.
func CreateOrFetchCachePvc(ctx context.Context, c client.Client, pvc *corev1.PersistentVolumeClaim) (*corev1.PersistentVolumeClaim, bool, error) {
	err := c.Create(ctx, pvc)
	if err == nil {
		return pvc, true, nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return nil, false, fmt.Errorf("create PVC %s/%s: %w", pvc.Namespace, pvc.Name, err)
	}
	existing := &corev1.PersistentVolumeClaim{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(pvc), existing); err != nil {
		return nil, false, fmt.Errorf("fetch PVC %s/%s: %w", pvc.Namespace, pvc.Name, err)
	}
	if !hasSameController(existing, pvc) {
		return nil, false, fmt.Errorf("PVC %s/%s already exists and is not owned by the artifact", pvc.Namespace, pvc.Name)
	}
	return existing, false, nil
}

// FetchCachePvc reads the cache PVC of a sideloaded artifact.
func FetchCachePvc(
	ctx context.Context,
	c client.Client,
	artifact *aimv1alpha2.AIMArtifact,
) (*corev1.PersistentVolumeClaim, error) {
	name := aimartifact.GenerateCachePvcName(asV1alpha1(artifact))
	pvc := &corev1.PersistentVolumeClaim{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: artifact.Namespace, Name: name}, pvc); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("cache PVC %s/%s does not exist; prepare the artifact first", artifact.Namespace, name)
		}
		return nil, fmt.Errorf("fetch PVC %s/%s: %w", artifact.Namespace, name, err)
	}
	return pvc, nil
}

func hasSameController(existing, desired client.Object) bool {
	existingOwner := controllerOwnerUID(existing)
	return existingOwner != "" && existingOwner == controllerOwnerUID(desired)
}

func controllerOwnerUID(obj client.Object) string {
	for _, ref := range obj.GetOwnerReferences() {
		if ref.Controller != nil && *ref.Controller {
			return string(ref.UID)
		}
	}
	return ""
}

// FetchVolumeBindingMode returns when the PVC's storage class binds volumes,
// following the cluster default when the PVC names no class. It returns an
// empty mode when that cannot be determined.
func FetchVolumeBindingMode(ctx context.Context, c client.Client, pvc *corev1.PersistentVolumeClaim) (storagev1.VolumeBindingMode, error) {
	if pvc.Spec.StorageClassName != nil && *pvc.Spec.StorageClassName != "" {
		class := &storagev1.StorageClass{}
		if err := c.Get(ctx, client.ObjectKey{Name: *pvc.Spec.StorageClassName}, class); err != nil {
			return "", fmt.Errorf("fetch StorageClass %s: %w", *pvc.Spec.StorageClassName, err)
		}
		return volumeBindingMode(class), nil
	}
	classes := &storagev1.StorageClassList{}
	if err := c.List(ctx, classes); err != nil {
		return "", fmt.Errorf("list StorageClasses: %w", err)
	}
	for i := range classes.Items {
		if classes.Items[i].Annotations[annotationDefaultStorageClass] == "true" {
			return volumeBindingMode(&classes.Items[i]), nil
		}
	}
	return "", nil
}

func volumeBindingMode(class *storagev1.StorageClass) storagev1.VolumeBindingMode {
	if class.VolumeBindingMode == nil {
		return storagev1.VolumeBindingImmediate
	}
	return *class.VolumeBindingMode
}
