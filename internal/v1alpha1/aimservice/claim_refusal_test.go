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
	"testing"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/utils/ptr"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
)

// A quota that refuses a DRA pod's ResourceClaim leaves the pod Pending, and
// only the pod's events say why.
func TestInferenceServicePodsHealthReportsRefusedResourceClaims(t *testing.T) {
	claimPod := func(name string, created bool) corev1.Pod {
		pod := corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "ns", UID: types.UID(name + "-uid")},
			Spec: corev1.PodSpec{ResourceClaims: []corev1.PodResourceClaim{{
				Name:                      "gpus",
				ResourceClaimTemplateName: ptr.To("svc-gpus-abc"),
			}}},
			Status: corev1.PodStatus{Phase: corev1.PodPending},
		}
		if created {
			pod.Status.ResourceClaimStatuses = []corev1.PodResourceClaimStatus{{Name: "gpus", ResourceClaimName: ptr.To(name + "-gpus")}}
		}
		return pod
	}
	readyPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "ready", Namespace: "ns", UID: "ready-uid"},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	refusal := func(pod string, message string, at metav1.Time) *corev1.Event {
		return &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{Name: pod + "." + at.Format("150405"), Namespace: "ns"},
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Namespace: "ns", Name: pod, UID: types.UID(pod + "-uid")},
			Reason:         PodEventReasonFailedResourceClaimCreation,
			Type:           corev1.EventTypeWarning,
			Message:        message,
			LastTimestamp:  at,
		}
	}
	earlier := metav1.Unix(1000, 0)
	later := metav1.Unix(2000, 0)
	quota := `PodResourceClaim gpus: resourceclaims "pending-gpus" is forbidden: exceeded quota: gpu`

	tests := []struct {
		name        string
		pods        []corev1.Pod
		events      []*corev1.Event
		wantRefused bool
	}{
		{
			name:        "the claim was refused",
			pods:        []corev1.Pod{claimPod("pending", false)},
			events:      []*corev1.Event{refusal("pending", "an earlier error", earlier), refusal("pending", quota, later)},
			wantRefused: true,
		},
		{
			name:        "Kubernetes combined similar refusals",
			pods:        []corev1.Pod{claimPod("pending", false)},
			events:      []*corev1.Event{refusal("pending", "(combined from similar events): "+quota, later)},
			wantRefused: true,
		},
		{
			name:   "the claim was created after a refusal",
			pods:   []corev1.Pod{claimPod("pending", true)},
			events: []*corev1.Event{refusal("pending", quota, later)},
		},
		{
			name: "the claim is not created yet",
			pods: []corev1.Pod{claimPod("pending", false)},
		},
		{
			name:   "a ready pod serves",
			pods:   []corev1.Pod{readyPod, claimPod("pending", false)},
			events: []*corev1.Event{refusal("pending", quota, later)},
		},
		{
			name:   "the refusal is another pod's",
			pods:   []corev1.Pod{claimPod("pending", false)},
			events: []*corev1.Event{refusal("other", quota, later)},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clientset := fake.NewClientset()
			for _, event := range tt.events {
				if _, err := clientset.CoreV1().Events("ns").Create(context.Background(), event, metav1.CreateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			pods := &controllerutils.FetchResult[*corev1.PodList]{Value: &corev1.PodList{Items: tt.pods}}
			health, ok := inferenceServicePodsHealth(context.Background(), clientset, &aimv1alpha2.AIMService{}, controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler]{}, pods)
			if !ok {
				t.Fatal("inferenceServicePodsHealth() reported nothing for a fetched pod list")
			}
			refused := health.GetState() == constants.AIMStatusFailed && health.GetReason() == aimv1alpha1.AIMServiceReasonPodCreationFailed
			if refused != tt.wantRefused {
				t.Fatalf("health = %s/%s %q, want refused: %t", health.GetState(), health.GetReason(), health.Message, tt.wantRefused)
			}
			if refused && !strings.Contains(health.Message, "pod pending: "+quota) {
				t.Errorf("message = %q, want the latest refusal of pod pending", health.Message)
			}
		})
	}
}
