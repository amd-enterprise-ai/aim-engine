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

package controller

import (
	"context"
	"testing"

	servingv1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimservice"
)

func TestFindServicesForInferenceServiceEvent_refusedResourceClaim(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, servingv1beta1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	isvc := &servingv1beta1.InferenceService{ObjectMeta: metav1.ObjectMeta{
		Name:            "chat-x1y2",
		Namespace:       "team-a",
		OwnerReferences: []metav1.OwnerReference{{Kind: aimServiceKind, Name: "chat", APIVersion: "aim.eai.amd.com/v1alpha2"}},
	}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name:      "chat-x1y2-predictor-abc",
		Namespace: "team-a",
		Labels:    map[string]string{constants.LabelKServeInferenceService: isvc.Name},
	}}
	r := &AIMServiceReconciler{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(isvc, pod).Build()}

	event := func(reason string) *corev1.Event {
		return &corev1.Event{
			InvolvedObject: corev1.ObjectReference{Kind: "Pod", Namespace: pod.Namespace, Name: pod.Name},
			Reason:         reason,
			Type:           corev1.EventTypeWarning,
		}
	}
	requests := r.findServicesForInferenceServiceEvent(context.Background(), event(aimservice.PodEventReasonFailedResourceClaimCreation))
	if len(requests) != 1 || requests[0].Name != "chat" || requests[0].Namespace != "team-a" {
		t.Fatalf("requests = %v, want the owning AIMService team-a/chat", requests)
	}
	if requests := r.findServicesForInferenceServiceEvent(context.Background(), event("FailedScheduling")); len(requests) != 0 {
		t.Fatalf("requests = %v, want none for other pod events", requests)
	}
}
