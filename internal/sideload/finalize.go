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
	"time"

	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimartifact"
)

const adoptionPollInterval = 2 * time.Second

// MarkReady sets the artifact's status to Ready while it is paused. Once
// reconciliation resumes, the controller sees a Ready artifact and starts no
// download Job.
func MarkReady(ctx context.Context, c client.Client, artifact *aimv1alpha2.AIMArtifact) error {
	if !IsPaused(artifact) {
		return fmt.Errorf("AIMArtifact %s/%s is not paused, so the controller owns its status", artifact.Namespace, artifact.Name)
	}
	patch := fmt.Appendf(nil, `{"status":{"status":%q}}`, constants.AIMStatusReady)
	if err := c.Status().Patch(ctx, artifact, client.RawPatch(types.MergePatchType, patch)); err != nil {
		return fmt.Errorf("mark AIMArtifact %s/%s Ready: %w", artifact.Namespace, artifact.Name, err)
	}
	return nil
}

// ResumeReconciliation removes the annotation that pauses the controller.
func ResumeReconciliation(ctx context.Context, c client.Client, artifact *aimv1alpha2.AIMArtifact) error {
	patch := fmt.Appendf(nil, `{"metadata":{"annotations":{%q:null}}}`, constants.AnnotationReconciliationPaused)
	if err := c.Patch(ctx, artifact, client.RawPatch(types.MergePatchType, patch)); err != nil {
		return fmt.Errorf("resume reconciliation of AIMArtifact %s/%s: %w", artifact.Namespace, artifact.Name, err)
	}
	return nil
}

// WaitForAdoption waits until the controller has reconciled the resumed
// artifact: Ready, with status.persistentVolumeClaim naming the sideloaded PVC
// and no download Job. It reports the artifact's status through onUpdate.
func WaitForAdoption(
	ctx context.Context,
	c client.Client,
	artifact *aimv1alpha2.AIMArtifact,
	pvcName string,
	onUpdate func(detail string),
) (*aimv1alpha2.AIMArtifact, error) {
	key := client.ObjectKeyFromObject(artifact)
	current := &aimv1alpha2.AIMArtifact{}
	err := wait.PollUntilContextCancel(ctx, adoptionPollInterval, true, func(ctx context.Context) (bool, error) {
		if err := c.Get(ctx, key, current); err != nil {
			return false, fmt.Errorf("fetch AIMArtifact %s: %w", key, err)
		}
		if err := checkNoDownloadJob(ctx, c, current); err != nil {
			return false, err
		}
		status := current.Status.Status
		onUpdate(fmt.Sprintf("status %s", orUnknown(string(status))))
		switch {
		case status == constants.AIMStatusFailed:
			return false, fmt.Errorf("AIMArtifact %s failed: %s", key, readyConditionMessage(current))
		case status != constants.AIMStatusReady:
			return false, nil
		}
		return current.Status.PersistentVolumeClaim == pvcName, nil
	})
	if err != nil {
		return nil, err
	}
	return current, nil
}

// checkNoDownloadJob fails if the controller started downloading, which means
// it did not take the artifact as Ready.
func checkNoDownloadJob(ctx context.Context, c client.Client, artifact *aimv1alpha2.AIMArtifact) error {
	name := aimartifact.DownloadJobName(asV1alpha1(artifact))
	err := c.Get(ctx, client.ObjectKey{Namespace: artifact.Namespace, Name: name}, &batchv1.Job{})
	switch {
	case apierrors.IsNotFound(err):
		return nil
	case err != nil:
		return fmt.Errorf("check for download Job %s: %w", name, err)
	default:
		return fmt.Errorf("the controller started download Job %s, so it did not adopt the sideloaded files", name)
	}
}

func readyConditionMessage(artifact *aimv1alpha2.AIMArtifact) string {
	if condition := meta.FindStatusCondition(artifact.Status.Conditions, controllerutils.ConditionTypeReady); condition != nil && condition.Message != "" {
		return condition.Message
	}
	return "no reason given"
}

func orUnknown(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}
