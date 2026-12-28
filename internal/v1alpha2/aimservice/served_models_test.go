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
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/go-logr/logr"
	kservev1alpha2 "github.com/kserve/kserve/pkg/apis/serving/v1alpha2"
	servingv1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/aimadapter"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/serving"
)

const testAdapterName = "lora-a"

// countingServedModelLister records the pods it is asked about and answers
// that every pod serves testAdapterName.
type countingServedModelLister struct {
	mu   sync.Mutex
	pods []string
}

func (l *countingServedModelLister) ListModels(_ context.Context, pod *corev1.Pod) ([]string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pods = append(l.pods, pod.Name)
	return []string{"org/base", testAdapterName}, nil
}

func (l *countingServedModelLister) queried() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.pods...)
}

func readyServingPod(name, container string) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name)},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name:  container,
			Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: constants.DefaultHTTPPort}},
		}}},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			PodIP:      "10.0.0.1",
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
}

func podsResult(pods ...corev1.Pod) *controllerutils.FetchResult[*corev1.PodList] {
	return &controllerutils.FetchResult[*corev1.PodList]{Value: &corev1.PodList{Items: pods}}
}

// adapterService returns a service whose status records testAdapterName in
// the given state.
func adapterService(state aimv1alpha1.AIMAdapterState) *aimv1alpha2.AIMService {
	return &aimv1alpha2.AIMService{
		ObjectMeta: metav1.ObjectMeta{Name: testServiceName, Namespace: "ns", UID: "svc-uid"},
		Status: aimv1alpha1.AIMServiceStatus{Adapters: []aimv1alpha1.AIMServiceAdapterStatus{{
			Name:        testAdapterName,
			AdapterPath: testAdapterName,
			State:       state,
		}}},
	}
}

func stagedAdapterState(served aimadapter.ServedModelObservation) aimadapter.State {
	return aimadapter.State{
		Adapters: []aimadapter.Observation{{
			Name:        testAdapterName,
			AdapterPath: testAdapterName,
			State:       aimv1alpha1.AdapterStateDownloaded,
		}},
		ServedModels: served,
	}
}

func TestFetchServedModelsOnlyOnceAnAdapterIsStaged(t *testing.T) {
	pod := readyServingPod("predictor-a", constants.ContainerKServe)
	tests := []struct {
		name        string
		state       aimv1alpha1.AIMAdapterState
		pods        *controllerutils.FetchResult[*corev1.PodList]
		noLister    bool
		wantFetched bool
	}{
		{name: "adapter still staging", state: aimv1alpha1.AdapterStateDownloading, pods: podsResult(pod)},
		{name: "adapter staged", state: aimv1alpha1.AdapterStateDownloaded, pods: podsResult(pod), wantFetched: true},
		{name: "adapter loaded", state: aimv1alpha1.AdapterStateLoaded, pods: podsResult(pod), wantFetched: true},
		{name: "serving pods not fetched", state: aimv1alpha1.AdapterStateDownloaded},
		{
			name:  "serving pod list failed",
			state: aimv1alpha1.AdapterStateDownloaded,
			pods:  &controllerutils.FetchResult[*corev1.PodList]{Error: errors.New("list failed")},
		},
		{name: "no lister configured", state: aimv1alpha1.AdapterStateDownloaded, pods: podsResult(pod), noLister: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lister := &countingServedModelLister{}
			r := &ProfileServiceReconciler{ServedModelLister: lister}
			if tt.noLister {
				r.ServedModelLister = nil
			}

			got := r.fetchServedModels(context.Background(), logr.Discard(), adapterService(tt.state), tt.pods)

			wantRequests := 0
			if tt.wantFetched {
				wantRequests = 1
			}
			if got.Fetched != tt.wantFetched || len(lister.queried()) != wantRequests {
				t.Fatalf("fetched = %v with %d requests, want %v with %d", got.Fetched, len(lister.queried()), tt.wantFetched, wantRequests)
			}
		})
	}
}

func TestFetchServedModelsReusesARecentObservation(t *testing.T) {
	lister := &countingServedModelLister{}
	r := &ProfileServiceReconciler{ServedModelLister: lister}
	service := adapterService(aimv1alpha1.AdapterStateDownloaded)
	pods := podsResult(readyServingPod("predictor-a", constants.ContainerKServe), readyServingPod("predictor-b", constants.ContainerKServe))

	first := r.fetchServedModels(context.Background(), logr.Discard(), service, pods)
	second := r.fetchServedModels(context.Background(), logr.Discard(), service, pods)

	if requests := len(lister.queried()); requests != 2 {
		t.Fatalf("two reconciles sent %d requests, want one round of 2", requests)
	}
	if !first.Complete || first.Replicas != 2 || second.LoadedReplicas[testAdapterName] != 2 {
		t.Fatalf("observations = %+v then %+v, want both replicas serving the adapter", first, second)
	}
}

func TestServingPodsFollowTheServingAPI(t *testing.T) {
	isvcPods := podsResult(readyServingPod("predictor-a", constants.ContainerKServe))
	llmPods := podsResult(readyServingPod("workload-a", serving.LLMInferenceServiceContainerName))
	isvcGone := controllerutils.FetchResult[*servingv1beta1.InferenceService]{
		Error: apierrors.NewNotFound(schema.GroupResource{Group: "serving.kserve.io", Resource: "inferenceservices"}, "svc"),
	}
	llmGone := controllerutils.FetchResult[*kservev1alpha2.LLMInferenceService]{
		Error: apierrors.NewNotFound(schema.GroupResource{Group: "serving.kserve.io", Resource: "llminferenceservices"}, "svc"),
	}
	tests := []struct {
		name      string
		fetch     ServiceFetchResult
		wantPod   string
		wantEmpty bool
		wantNil   bool
	}{
		{name: "InferenceService predictor pods", fetch: ServiceFetchResult{inferenceServicePods: isvcPods, llmInferenceServicePods: llmPods}, wantPod: "predictor-a"},
		{name: "LLMInferenceService workload pods", fetch: ServiceFetchResult{servesLLM: true, inferenceServicePods: isvcPods, llmInferenceServicePods: llmPods}, wantPod: "workload-a"},
		{name: "absent InferenceService", fetch: ServiceFetchResult{inferenceService: isvcGone}, wantEmpty: true},
		{name: "absent LLMInferenceService", fetch: ServiceFetchResult{servesLLM: true, llmInferenceService: llmGone}, wantEmpty: true},
		{
			name:    "InferenceService fetch failed",
			fetch:   ServiceFetchResult{inferenceService: controllerutils.FetchResult[*servingv1beta1.InferenceService]{Error: errors.New("timeout")}},
			wantNil: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.fetch.servingPods()
			switch {
			case tt.wantNil:
				if got != nil {
					t.Fatalf("serving pods = %+v, want unknown", got)
				}
			case tt.wantEmpty:
				if got == nil || !got.OK() || got.Value == nil || len(got.Value.Items) != 0 {
					t.Fatalf("serving pods = %+v, want an empty list", got)
				}
			default:
				if got == nil || got.Value == nil || len(got.Value.Items) != 1 || got.Value.Items[0].Name != tt.wantPod {
					t.Fatalf("serving pods = %+v, want %s", got, tt.wantPod)
				}
			}
		})
	}
}

func TestLLMInferenceServiceAdaptersReachLoaded(t *testing.T) {
	lister := &countingServedModelLister{}
	r := &ProfileServiceReconciler{ServedModelLister: lister}
	service := adapterService(aimv1alpha1.AdapterStateDownloaded)
	service.Spec.ServingAPI = aimv1alpha1.ServingAPILLMInferenceService
	fetch := ServiceFetchResult{
		service:                 service,
		servesLLM:               true,
		llmInferenceServicePods: podsResult(readyServingPod("workload-a", serving.LLMInferenceServiceContainerName)),
	}

	observation := r.fetchServedModels(context.Background(), logr.Discard(), service, fetch.servingPods())
	status := service.Status.DeepCopy()
	aimadapter.DecorateStatus(status, controllerutils.NewConditionManager(nil), stagedAdapterState(observation))

	if queried := lister.queried(); len(queried) != 1 || queried[0] != "workload-a" {
		t.Fatalf("queried pods = %v, want the LLMInferenceService workload pod", queried)
	}
	if got := status.Adapters[0]; got.State != aimv1alpha1.AdapterStateLoaded || got.LoadedReplicas != "1/1" {
		t.Fatalf("adapter status = %+v, want Loaded 1/1", got)
	}
}

func TestPlanResourcesRequestsTheServedModelPoll(t *testing.T) {
	served := func(replicas, loaded int) aimadapter.ServedModelObservation {
		return aimadapter.ServedModelObservation{
			Fetched:        true,
			Complete:       true,
			ObservedAt:     metav1.Now(),
			Replicas:       replicas,
			LoadedReplicas: map[string]int{testAdapterName: loaded},
		}
	}
	const jitter = 5 * time.Second
	tests := []struct {
		name      string
		configErr error
		served    aimadapter.ServedModelObservation
		wantMin   time.Duration
		wantMax   time.Duration
	}{
		{name: "adapter missing from a replica", served: served(2, 1), wantMin: 30*time.Second - jitter, wantMax: 30*time.Second + jitter},
		{name: "every replica serves the adapter", served: served(2, 2), wantMin: 5*time.Minute - jitter, wantMax: 5*time.Minute + jitter},
		{name: "no ready replica", served: served(0, 0)},
		{name: "no observation this cycle"},
		{
			name:      "configuration error keeps polling the running workload",
			configErr: errors.New("invalid adapter configuration"),
			served:    served(2, 1),
			wantMin:   30*time.Second - jitter,
			wantMax:   30*time.Second + jitter,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := adapterService(aimv1alpha1.AdapterStateDownloaded)
			obs := ServiceObservation{
				ServiceFetchResult: ServiceFetchResult{service: service},
				configErr:          tt.configErr,
				adapterState:       stagedAdapterState(tt.served),
			}

			plan := (&ProfileServiceReconciler{}).PlanResources(context.Background(),
				controllerutils.ReconcileContext[*aimv1alpha2.AIMService]{Object: service}, obs)

			if plan.RequeueAfter < tt.wantMin || plan.RequeueAfter > tt.wantMax {
				t.Fatalf("requeue = %s, want within [%s, %s]", plan.RequeueAfter, tt.wantMin, tt.wantMax)
			}
		})
	}
}

func TestDecorateStatusReportsAdapterLoadObservedOutsideReady(t *testing.T) {
	ready := metav1.Condition{
		Type:   controllerutils.ConditionTypeReady,
		Status: metav1.ConditionTrue,
		Reason: "AllComponentsReady",
	}
	failing := aimadapter.ServedModelObservation{
		Fetched:        true,
		Replicas:       1,
		FailedReplicas: 1,
		Failures:       []string{"predictor-a: query models: HTTP 503"},
	}
	service := adapterService(aimv1alpha1.AdapterStateLoaded)
	status := service.Status.DeepCopy()
	cm := controllerutils.NewConditionManager([]metav1.Condition{ready})

	(&ProfileServiceReconciler{}).DecorateStatus(status, cm, ServiceObservation{
		ServiceFetchResult: ServiceFetchResult{service: service},
		adapterState:       stagedAdapterState(failing),
	})

	loadObserved := cm.Get(aimv1alpha1.AIMServiceConditionAdapterLoadObserved)
	if loadObserved == nil || loadObserved.Status != metav1.ConditionFalse ||
		loadObserved.Reason != aimv1alpha1.AIMServiceReasonReplicasUnreachable {
		t.Fatalf("AdapterLoadObserved = %+v, want False/ReplicasUnreachable", loadObserved)
	}
	if got := cm.Get(controllerutils.ConditionTypeReady); got == nil || got.Status != metav1.ConditionTrue {
		t.Fatalf("Ready = %+v, want it untouched", got)
	}
	if got := status.Adapters[0]; got.State != aimv1alpha1.AdapterStateLoaded {
		t.Fatalf("adapter status = %+v, want the last reported Loaded kept", got)
	}

	// Removing every adapter removes the condition with them.
	plain := &aimv1alpha2.AIMService{ObjectMeta: service.ObjectMeta}
	(&ProfileServiceReconciler{}).DecorateStatus(&aimv1alpha1.AIMServiceStatus{}, cm, ServiceObservation{
		ServiceFetchResult: ServiceFetchResult{service: plain},
	})
	if got := cm.Get(aimv1alpha1.AIMServiceConditionAdapterLoadObserved); got != nil {
		t.Fatalf("AdapterLoadObserved = %+v on a service without adapters, want none", got)
	}
}

func TestReconcilerWithoutListerReportsTheStagedState(t *testing.T) {
	service := adapterService(aimv1alpha1.AdapterStateDownloaded)
	r := &ProfileServiceReconciler{}

	observation := r.fetchServedModels(context.Background(), logr.Discard(), service,
		podsResult(readyServingPod("predictor-a", constants.ContainerKServe)))
	status := service.Status.DeepCopy()
	cm := controllerutils.NewConditionManager(nil)
	aimadapter.DecorateStatus(status, cm, stagedAdapterState(observation))

	if got := status.Adapters[0]; got.State != aimv1alpha1.AdapterStateDownloaded || got.LoadedReplicas != "" {
		t.Fatalf("adapter status = %+v, want Downloaded without loadedReplicas", got)
	}
	if got := cm.Get(aimv1alpha1.AIMServiceConditionAdapterLoadObserved); got != nil {
		t.Fatalf("AdapterLoadObserved = %+v without a lister, want none", got)
	}
}
