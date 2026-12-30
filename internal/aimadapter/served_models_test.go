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

package aimadapter

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/serving"
)

const (
	testLoraA = "lora-a"
	testLoraB = "lora-b"
)

// fakeServedModelLister answers from fixed maps. A positive delay holds each
// call until it elapses or the context ends; hang holds it until the context
// ends.
type fakeServedModelLister struct {
	models map[string][]string
	errs   map[string]error
	delay  time.Duration
	hang   bool
	calls  atomic.Int32
}

func (f *fakeServedModelLister) ListModels(ctx context.Context, pod *corev1.Pod) ([]string, error) {
	f.calls.Add(1)
	if f.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.delay > 0 {
		select {
		case <-time.After(f.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := f.errs[pod.Name]; err != nil {
		return nil, err
	}
	return f.models[pod.Name], nil
}

func readyServingPod(name, ip string) corev1.Pod {
	return corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: types.UID("uid-" + name)},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			PodIP: ip,
			Conditions: []corev1.PodCondition{{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			}},
		},
	}
}

func servingPodList(n int) *corev1.PodList {
	pods := &corev1.PodList{}
	for i := range n {
		pods.Items = append(pods.Items, readyServingPod(fmt.Sprintf("replica-%02d", i), fmt.Sprintf("10.0.%d.%d", i/250, i%250+1)))
	}
	return pods
}

// podServedBy returns a ready pod whose inference container declares the
// server's port as its http port.
func podServedBy(t *testing.T, server *httptest.Server) *corev1.Pod {
	t.Helper()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	return podListeningOn(t, serverURL.Host)
}

// podListeningOn returns a ready pod whose inference container declares the
// port of address as its http port.
func podListeningOn(t *testing.T, address string) *corev1.Pod {
	t.Helper()
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatalf("split server address: %v", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatalf("parse server port: %v", err)
	}
	pod := readyServingPod("replica-a", host)
	pod.Spec.Containers = []corev1.Container{{
		Name:  constants.ContainerKServe,
		Ports: []corev1.ContainerPort{{Name: "metrics", ContainerPort: 9090}, {Name: "http", ContainerPort: int32(port)}},
	}}
	return &pod
}

func noProxy(*http.Request) (*url.URL, error) { return nil, nil }

func TestHTTPServedModelListerListModels(t *testing.T) {
	var redirectTargetHits atomic.Int32
	redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		redirectTargetHits.Add(1)
		_, _ = w.Write([]byte(`{"data":[{"id":"redirected"}]}`))
	}))
	defer redirectTarget.Close()

	tests := []struct {
		name       string
		handler    http.HandlerFunc
		pod        func(*corev1.Pod) *corev1.Pod
		cancelCtx  bool
		wantModels []string
		wantErr    string
	}{
		{
			name: "200 with models",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/models" {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"org/base"},{"id":"lora-a"},{"id":""}]}`))
			},
			wantModels: []string{"org/base", testLoraA},
		},
		{
			name:       "200 with an empty list",
			handler:    func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[]}`)) },
			wantModels: []string{},
		},
		{
			name:    "404",
			handler: http.NotFound,
			wantErr: "query models: HTTP 404",
		},
		{
			name:    "500",
			handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			wantErr: "query models: HTTP 500",
		},
		{
			name:    "malformed JSON",
			handler: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[`)) },
			wantErr: "decode models response",
		},
		{
			name: "body over 1 MiB",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"data":[{"id":"` + strings.Repeat("a", servedModelsResponseLimit) + `"}]}`))
			},
			wantErr: "decode models response",
		},
		{
			name: "302 redirect is not followed",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, redirectTarget.URL+"/v1/models", http.StatusFound)
			},
			wantErr: "query models: HTTP 302",
		},
		{
			name:    "pod without an IP",
			handler: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[]}`)) },
			pod: func(pod *corev1.Pod) *corev1.Pod {
				pod.Status.PodIP = ""
				return pod
			},
			wantErr: "serving pod has no IP",
		},
		{
			name:      "cancelled context",
			handler:   func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"data":[]}`)) },
			cancelCtx: true,
			wantErr:   context.Canceled.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(tt.handler)
			defer server.Close()
			pod := podServedBy(t, server)
			if tt.pod != nil {
				pod = tt.pod(pod)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancelCtx {
				cancel()
			}

			models, err := newHTTPServedModelLister(noProxy).ListModels(ctx, pod)

			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ListModels error = %v, want one containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ListModels: %v", err)
			}
			if !reflect.DeepEqual(models, tt.wantModels) {
				t.Fatalf("models = %#v, want %#v", models, tt.wantModels)
			}
		})
	}
	if hits := redirectTargetHits.Load(); hits != 0 {
		t.Fatalf("redirect target received %d requests, want none", hits)
	}
}

func TestHTTPServedModelListerWithoutClientFails(t *testing.T) {
	pod := readyServingPod("replica-a", "10.0.0.1")
	if _, err := (HTTPServedModelLister{}).ListModels(context.Background(), &pod); err == nil {
		t.Fatal("a lister built without NewHTTPServedModelLister must not send requests")
	}
}

func TestHTTPServedModelListerLogsProxyOnce(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		_, _ = w.Write([]byte(`{"data":[{"id":"lora-a"}]}`))
	}))
	defer proxy.Close()
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatalf("parse proxy URL: %v", err)
	}
	proxyURL.User = url.UserPassword("user", "proxy-secret")

	tests := []struct {
		name          string
		proxy         func(*http.Request) (*url.URL, error)
		wantLogs      int
		wantProxyHits int32
	}{
		{name: "proxied", proxy: http.ProxyURL(proxyURL), wantLogs: 1, wantProxyHits: 4},
		{name: "direct", proxy: noProxy, wantLogs: 0, wantProxyHits: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			proxyHits.Store(0)
			var mu sync.Mutex
			var lines []string
			ctx := logf.IntoContext(context.Background(), funcr.New(func(_, args string) {
				mu.Lock()
				defer mu.Unlock()
				lines = append(lines, args)
			}, funcr.Options{}))
			lister := newHTTPServedModelLister(tt.proxy)
			// A direct request needs a reachable pod; a proxied one never
			// contacts the pod address.
			direct := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"data":[]}`))
			}))
			defer direct.Close()
			pod := podServedBy(t, direct)

			for range 4 {
				if _, err := lister.ListModels(ctx, pod); err != nil {
					t.Fatalf("ListModels: %v", err)
				}
			}

			mu.Lock()
			defer mu.Unlock()
			if len(lines) != tt.wantLogs {
				t.Fatalf("logged %d lines, want %d: %v", len(lines), tt.wantLogs, lines)
			}
			if got := proxyHits.Load(); got != tt.wantProxyHits {
				t.Fatalf("proxy received %d requests, want %d", got, tt.wantProxyHits)
			}
			for _, line := range lines {
				if !strings.Contains(line, proxyURL.Host) || strings.Contains(line, "proxy-secret") {
					t.Fatalf("proxy log line = %s, want the proxy host without credentials", line)
				}
			}
		})
	}
}

func TestServingPort(t *testing.T) {
	tests := []struct {
		name       string
		containers []corev1.Container
		want       int32
	}{
		{
			name: "InferenceService port named http",
			containers: []corev1.Container{
				{Name: "queue-proxy", Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8012}}},
				{Name: constants.ContainerKServe, Ports: []corev1.ContainerPort{{Name: "grpc", ContainerPort: 9000}, {Name: "http", ContainerPort: 8080}}},
			},
			want: 8080,
		},
		{
			name:       "LLMInferenceService workload port named http",
			containers: []corev1.Container{{Name: serving.LLMInferenceServiceContainerName, Ports: []corev1.ContainerPort{{Name: "http", ContainerPort: 8001}}}},
			want:       8001,
		},
		{
			name:       "first port without one named http",
			containers: []corev1.Container{{Name: constants.ContainerKServe, Ports: []corev1.ContainerPort{{ContainerPort: 8081}, {ContainerPort: 8082}}}},
			want:       8081,
		},
		{
			name:       "no declared port",
			containers: []corev1.Container{{Name: constants.ContainerKServe}},
			want:       constants.DefaultHTTPPort,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pod := &corev1.Pod{Spec: corev1.PodSpec{Containers: tt.containers}}
			if got := servingPort(pod); got != tt.want {
				t.Fatalf("servingPort = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestFetchServedModelsAggregatesReadyReplicas(t *testing.T) {
	notReady := readyServingPod("not-ready", "10.0.0.3")
	notReady.Status.Conditions[0].Status = corev1.ConditionFalse
	pods := &corev1.PodList{Items: []corev1.Pod{
		readyServingPod("replica-a", "10.0.0.1"),
		readyServingPod("replica-b", "10.0.0.2"),
		notReady,
	}}
	lister := &fakeServedModelLister{models: map[string][]string{
		"replica-a": {"base", testLoraA, testLoraA},
		"replica-b": {"base", testLoraA, testLoraB},
	}}

	got := FetchServedModels(context.Background(), lister, pods)

	if !got.Fetched || !got.Complete {
		t.Fatalf("observation should be fetched and complete: %+v", got)
	}
	if got.Replicas != 2 || got.FailedReplicas != 0 {
		t.Fatalf("replica counts = %d total, %d failed; want 2, 0", got.Replicas, got.FailedReplicas)
	}
	if got.LoadedReplicas["base"] != 2 ||
		got.LoadedReplicas[testLoraA] != 2 ||
		got.LoadedReplicas[testLoraB] != 1 {
		t.Fatalf("unexpected model aggregation: %+v", got.LoadedReplicas)
	}
	if got.ObservedAt.IsZero() {
		t.Fatal("complete observation must carry ObservedAt")
	}
}

func TestFetchServedModelsIsIncompleteWhenAnyReplicaFails(t *testing.T) {
	pods := &corev1.PodList{Items: []corev1.Pod{
		readyServingPod("replica-b", "10.0.0.2"),
		readyServingPod("replica-a", "10.0.0.1"),
	}}
	lister := &fakeServedModelLister{
		models: map[string][]string{"replica-a": {"base", testLoraA}},
		errs:   map[string]error{"replica-b": errors.New("timeout")},
	}

	got := FetchServedModels(context.Background(), lister, pods)

	if !got.Fetched || got.Complete {
		t.Fatalf("partial observation must be fetched but not complete: %+v", got)
	}
	if got.Replicas != 2 || got.FailedReplicas != 1 {
		t.Fatalf("replica counts = %d total, %d failed; want 2, 1", got.Replicas, got.FailedReplicas)
	}
	if !reflect.DeepEqual(got.Failures, []string{"replica-b: timeout"}) {
		t.Fatalf("failure diagnostics = %v, want [replica-b: timeout]", got.Failures)
	}
	if !got.ObservedAt.IsZero() {
		t.Fatal("partial observation must not carry ObservedAt")
	}
}

// resettingListener reads each request and then resets the connection, so the
// client's error carries its own address with a new ephemeral port each time.
func resettingListener(t *testing.T) net.Listener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = conn.Read(make([]byte, 4096))
			_ = conn.(*net.TCPConn).SetLinger(0)
			_ = conn.Close()
		}
	}()
	return listener
}

func TestFetchServedModelsReportsAConnectionResetTheSameWayEachTime(t *testing.T) {
	pods := &corev1.PodList{Items: []corev1.Pod{*podListeningOn(t, resettingListener(t).Addr().String())}}
	lister := newHTTPServedModelLister(noProxy)

	first := FetchServedModels(context.Background(), lister, pods)
	second := FetchServedModels(context.Background(), lister, pods)

	if len(first.Failures) != 1 || !strings.Contains(first.Failures[0], "connection reset by peer") {
		t.Fatalf("failures = %v, want one connection reset", first.Failures)
	}
	if !reflect.DeepEqual(first.Failures, second.Failures) {
		t.Fatalf("identical failing polls report different failures:\n%v\n%v", first.Failures, second.Failures)
	}
}

func TestFetchServedModelsWithoutReadyReplicasIsCompleteAndEmpty(t *testing.T) {
	notReady := readyServingPod("replica-a", "10.0.0.1")
	notReady.Status.Conditions[0].Status = corev1.ConditionFalse
	lister := &fakeServedModelLister{}

	got := FetchServedModels(context.Background(), lister, &corev1.PodList{Items: []corev1.Pod{notReady}})

	if !got.Fetched || !got.Complete || got.Replicas != 0 || got.ObservedAt.IsZero() {
		t.Fatalf("observation = %+v, want fetched, complete, zero replicas", got)
	}
	if calls := lister.calls.Load(); calls != 0 {
		t.Fatalf("sent %d requests, want none", calls)
	}
}

func TestFetchServedModelsWithoutListerSendsNothing(t *testing.T) {
	got := FetchServedModels(context.Background(), nil, servingPodList(2))
	if got.Fetched || got.Complete || got.Replicas != 0 {
		t.Fatalf("observation = %+v, want unfetched", got)
	}
}

func TestFetchServedModelsQueriesReplicasBeyondTheConcurrencyCap(t *testing.T) {
	replicas := servedModelsMaxConcurrentRequests + 8
	pods := servingPodList(replicas)
	lister := &fakeServedModelLister{delay: servedModelsFetchTimeout / 5, models: map[string][]string{}}
	for _, pod := range pods.Items {
		lister.models[pod.Name] = []string{testLoraA}
	}

	got := FetchServedModels(context.Background(), lister, pods)

	if !got.Complete || got.Replicas != replicas || got.LoadedReplicas[testLoraA] != replicas {
		t.Fatalf("observation = %+v, want every one of %d replicas observed", got, replicas)
	}
	if calls := lister.calls.Load(); calls != int32(replicas) {
		t.Fatalf("sent %d requests, want %d", calls, replicas)
	}
}

func TestFetchServedModelsBoundsUnresponsiveReplicas(t *testing.T) {
	replicas := servedModelsMaxConcurrentRequests + 8
	lister := &fakeServedModelLister{hang: true}

	start := time.Now()
	got := FetchServedModels(context.Background(), lister, servingPodList(replicas))
	elapsed := time.Since(start)

	if elapsed > 2*servedModelsFetchTimeout {
		t.Fatalf("observation took %s, want about %s", elapsed, servedModelsFetchTimeout)
	}
	if got.Complete || got.FailedReplicas != replicas {
		t.Fatalf("observation = %+v, want all %d replicas failed", got, replicas)
	}
	// Replicas beyond the cap wait for a free request slot, which never comes
	// before the deadline.
	if calls := lister.calls.Load(); calls != servedModelsMaxConcurrentRequests {
		t.Fatalf("sent %d requests, want %d", calls, servedModelsMaxConcurrentRequests)
	}
	if len(got.Failures) != servedModelsFailureSamples || !strings.HasPrefix(got.Failures[0], "replica-00: ") {
		t.Fatalf("failures = %v, want the first %d by pod name", got.Failures, servedModelsFailureSamples)
	}
}

func TestRecentServedModelsReusesAnObservationWithinTheWindow(t *testing.T) {
	lister := &fakeServedModelLister{models: map[string][]string{"replica-00": {testLoraA}, "replica-01": {testLoraA}}}
	pods := servingPodList(2)
	var recent RecentServedModels
	ctx := context.Background()

	first := recent.Fetch(ctx, lister, "svc-a", pods)
	second := recent.Fetch(ctx, lister, "svc-a", pods)
	if calls := lister.calls.Load(); calls != 2 {
		t.Fatalf("two fetches within the window sent %d requests, want one round of 2", calls)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("reused observation = %+v, want %+v", second, first)
	}

	recent.Fetch(ctx, lister, "svc-b", pods)
	if calls := lister.calls.Load(); calls != 4 {
		t.Fatalf("another service sent %d requests in total, want 4", calls)
	}

	scaled := servingPodList(3)
	recent.Fetch(ctx, lister, "svc-a", scaled)
	if calls := lister.calls.Load(); calls != 7 {
		t.Fatalf("a changed replica set sent %d requests in total, want 7", calls)
	}

	recent.mu.Lock()
	for uid, entry := range recent.entries {
		entry.fetchedAt = entry.fetchedAt.Add(-servedModelsReuseWindow)
		recent.entries[uid] = entry
	}
	recent.mu.Unlock()
	recent.Fetch(ctx, lister, "svc-a", scaled)
	if calls := lister.calls.Load(); calls != 10 {
		t.Fatalf("an expired observation sent %d requests in total, want 10", calls)
	}
	recent.mu.Lock()
	defer recent.mu.Unlock()
	if _, kept := recent.entries["svc-b"]; kept || len(recent.entries) != 1 {
		t.Fatalf("entries = %v, want expired entries dropped", recent.entries)
	}
}

func TestRecentServedModelsIsSafeForConcurrentServices(t *testing.T) {
	lister := &fakeServedModelLister{models: map[string][]string{"replica-00": {testLoraA}}}
	pods := servingPodList(1)
	var recent RecentServedModels
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			recent.Fetch(context.Background(), lister, types.UID(fmt.Sprintf("svc-%d", i%4)), pods)
		})
	}
	wg.Wait()
	if calls := lister.calls.Load(); calls < 4 || calls > 16 {
		t.Fatalf("sent %d requests, want between one per service and one per fetch", calls)
	}
}

func pollTestService(uid string) *aimv1alpha2.AIMService {
	return &aimv1alpha2.AIMService{ObjectMeta: metav1.ObjectMeta{Name: "service-a", Namespace: "ns", UID: types.UID(uid)}}
}

func stagedObservation(name string) Observation {
	return Observation{Name: name, AdapterPath: name, ModelID: "org/" + name, State: aimv1alpha1.AdapterStateDownloaded}
}

func completeObservation(replicas int, loaded map[string]int) ServedModelObservation {
	return ServedModelObservation{
		Fetched:        true,
		Complete:       true,
		ObservedAt:     metav1.NewTime(time.Unix(100, 0)),
		Replicas:       replicas,
		LoadedReplicas: loaded,
	}
}

func failedObservation(replicas, failed int) ServedModelObservation {
	return ServedModelObservation{
		Fetched:        true,
		Replicas:       replicas,
		FailedReplicas: failed,
		Failures:       []string{"replica-b: query models: HTTP 503"},
		LoadedReplicas: map[string]int{},
	}
}

func unreachableCondition(since time.Time) metav1.Condition {
	return metav1.Condition{
		Type:               aimv1alpha1.AIMServiceConditionAdapterLoadObserved,
		Status:             metav1.ConditionFalse,
		Reason:             aimv1alpha1.AIMServiceReasonReplicasUnreachable,
		LastTransitionTime: metav1.NewTime(since),
	}
}

func jitterBounds(base time.Duration) (time.Duration, time.Duration) {
	half := time.Duration(servedModelsPollJitterRangeSeconds/2) * time.Second
	return base - half, base + half
}

func TestServedModelPollRequeueAfter(t *testing.T) {
	now := time.Now()
	staged := []Observation{stagedObservation(testLoraA)}
	tests := []struct {
		name       string
		adapters   []Observation
		served     ServedModelObservation
		conditions []metav1.Condition
		wantBase   time.Duration
		wantExact  time.Duration
	}{
		{name: "no staged adapter", adapters: []Observation{{Name: testLoraA, State: aimv1alpha1.AdapterStateDownloading}}, served: completeObservation(1, map[string]int{})},
		{name: "no observation this cycle", adapters: staged},
		{name: "no ready replica", adapters: staged, served: completeObservation(0, map[string]int{})},
		{name: "staged adapter missing from a replica", adapters: staged, served: completeObservation(2, map[string]int{testLoraA: 1}), wantBase: servedModelsPollInterval},
		{name: "failing observation", adapters: staged, served: failedObservation(2, 1), wantBase: servedModelsPollInterval},
		{name: "every replica serves every staged adapter", adapters: staged, served: completeObservation(2, map[string]int{testLoraA: 2}), wantBase: servedModelsSafetyPollInterval},
		{
			name:       "unreachable replicas requeue by the load state deadline",
			adapters:   staged,
			served:     failedObservation(2, 1),
			conditions: []metav1.Condition{unreachableCondition(now.Add(10*time.Second - servedModelsUnreachableBound))},
			wantExact:  10 * time.Second,
		},
		{
			name:       "a passed load state deadline keeps the poll interval",
			adapters:   staged,
			served:     failedObservation(2, 1),
			conditions: []metav1.Condition{unreachableCondition(now.Add(-2 * servedModelsUnreachableBound))},
			wantBase:   servedModelsPollInterval,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := pollTestService("uid-a")
			service.Status.Conditions = tt.conditions
			st := State{Adapters: tt.adapters, ServedModels: tt.served}

			got := ServedModelPollRequeueAfter(service, st, now)

			switch {
			case tt.wantExact > 0:
				if got != tt.wantExact {
					t.Fatalf("requeue = %s, want %s", got, tt.wantExact)
				}
			case tt.wantBase > 0:
				low, high := jitterBounds(tt.wantBase)
				if got < low || got > high {
					t.Fatalf("requeue = %s, want within [%s, %s]", got, low, high)
				}
				if got != ServedModelPollRequeueAfter(service, st, now) {
					t.Fatal("requeue must be the same on every call for one service")
				}
			default:
				if got != 0 {
					t.Fatalf("requeue = %s, want none", got)
				}
			}
		})
	}
}

func TestPollJitterStaysWithinItsRange(t *testing.T) {
	low, high := jitterBounds(0)
	seen := map[time.Duration]bool{}
	for i := range 500 {
		jitter := pollJitter(pollTestService(fmt.Sprintf("uid-%d", i)))
		if jitter < low || jitter > high {
			t.Fatalf("jitter = %s, want within [%s, %s]", jitter, low, high)
		}
		seen[jitter] = true
	}
	if len(seen) != servedModelsPollJitterRangeSeconds {
		t.Fatalf("saw %d distinct offsets, want %d", len(seen), servedModelsPollJitterRangeSeconds)
	}
}

func adapterStatus(name string, state aimv1alpha1.AIMAdapterState, loadedReplicas string) aimv1alpha1.AIMServiceAdapterStatus {
	lastObserved := metav1.NewTime(time.Unix(50, 0))
	return aimv1alpha1.AIMServiceAdapterStatus{
		Name:           name,
		AdapterPath:    name,
		ModelID:        "org/" + name,
		State:          state,
		LoadedReplicas: loadedReplicas,
		LastObserved:   &lastObserved,
	}
}

func TestDecorateStatusFoldsServedModels(t *testing.T) {
	type want struct {
		state          aimv1alpha1.AIMAdapterState
		loadedReplicas string
	}
	movedAdapter := stagedObservation(testLoraA)
	movedAdapter.AdapterPath = "lora-a-v2"
	tests := []struct {
		name       string
		previous   []aimv1alpha1.AIMServiceAdapterStatus
		conditions []metav1.Condition
		adapters   []Observation
		served     ServedModelObservation
		want       []want
	}{
		{
			name:     "every replica lists the adapter",
			adapters: []Observation{stagedObservation(testLoraA)},
			served:   completeObservation(2, map[string]int{testLoraA: 2}),
			want:     []want{{aimv1alpha1.AdapterStateLoaded, "2/2"}},
		},
		{
			name:     "partial load stays Downloaded with the loaded fraction",
			adapters: []Observation{stagedObservation(testLoraA)},
			served:   completeObservation(2, map[string]int{testLoraA: 1}),
			want:     []want{{aimv1alpha1.AdapterStateDownloaded, "1/2"}},
		},
		{
			name:     "two adapters are folded independently",
			adapters: []Observation{stagedObservation(testLoraA), stagedObservation(testLoraB)},
			served:   completeObservation(2, map[string]int{testLoraA: 2, testLoraB: 1}),
			want:     []want{{aimv1alpha1.AdapterStateLoaded, "2/2"}, {aimv1alpha1.AdapterStateDownloaded, "1/2"}},
		},
		{
			name:     "an incomplete observation keeps the last load state",
			previous: []aimv1alpha1.AIMServiceAdapterStatus{adapterStatus(testLoraA, aimv1alpha1.AdapterStateLoaded, "2/2")},
			adapters: []Observation{stagedObservation(testLoraA)},
			served:   failedObservation(2, 1),
			want:     []want{{aimv1alpha1.AdapterStateLoaded, "2/2"}},
		},
		{
			name:     "a cycle without an observation keeps the last load state",
			previous: []aimv1alpha1.AIMServiceAdapterStatus{adapterStatus(testLoraA, aimv1alpha1.AdapterStateDownloaded, "1/2")},
			adapters: []Observation{stagedObservation(testLoraA)},
			want:     []want{{aimv1alpha1.AdapterStateDownloaded, "1/2"}},
		},
		{
			name:     "a changed adapterPath does not inherit the last load state",
			previous: []aimv1alpha1.AIMServiceAdapterStatus{adapterStatus(testLoraA, aimv1alpha1.AdapterStateLoaded, "2/2")},
			adapters: []Observation{movedAdapter},
			served:   failedObservation(2, 1),
			want:     []want{{aimv1alpha1.AdapterStateDownloaded, ""}},
		},
		{
			name:     "no ready replica reports Downloaded without loadedReplicas",
			previous: []aimv1alpha1.AIMServiceAdapterStatus{adapterStatus(testLoraA, aimv1alpha1.AdapterStateLoaded, "1/1")},
			adapters: []Observation{stagedObservation(testLoraA)},
			served:   completeObservation(0, map[string]int{}),
			want:     []want{{aimv1alpha1.AdapterStateDownloaded, ""}},
		},
		{
			name:       "unreachable replicas within the bound keep Loaded",
			previous:   []aimv1alpha1.AIMServiceAdapterStatus{adapterStatus(testLoraA, aimv1alpha1.AdapterStateLoaded, "1/1")},
			conditions: []metav1.Condition{unreachableCondition(time.Now().Add(-time.Minute))},
			adapters:   []Observation{stagedObservation(testLoraA)},
			served:     failedObservation(1, 1),
			want:       []want{{aimv1alpha1.AdapterStateLoaded, "1/1"}},
		},
		{
			name: "unreachable replicas past the bound demote to Downloaded",
			previous: []aimv1alpha1.AIMServiceAdapterStatus{
				adapterStatus(testLoraA, aimv1alpha1.AdapterStateLoaded, "2/2"),
				adapterStatus(testLoraB, aimv1alpha1.AdapterStateDownloaded, "1/2"),
			},
			conditions: []metav1.Condition{unreachableCondition(time.Now().Add(-servedModelsUnreachableBound - time.Second))},
			adapters:   []Observation{stagedObservation(testLoraA), stagedObservation(testLoraB)},
			served:     failedObservation(2, 2),
			want:       []want{{aimv1alpha1.AdapterStateDownloaded, ""}, {aimv1alpha1.AdapterStateDownloaded, ""}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status := &aimv1alpha1.AIMServiceStatus{Adapters: tt.previous}
			cm := controllerutils.NewConditionManager(tt.conditions)

			DecorateStatus(status, cm, State{Adapters: tt.adapters, ServedModels: tt.served})

			if len(status.Adapters) != len(tt.want) {
				t.Fatalf("status.adapters = %+v, want %d entries", status.Adapters, len(tt.want))
			}
			for i, w := range tt.want {
				got := status.Adapters[i]
				if got.State != w.state || got.LoadedReplicas != w.loadedReplicas {
					t.Fatalf("adapter %s = %s %q, want %s %q", got.Name, got.State, got.LoadedReplicas, w.state, w.loadedReplicas)
				}
			}
		})
	}
}

func TestDecorateStatusSetsAdapterLoadObserved(t *testing.T) {
	staged := []Observation{stagedObservation(testLoraA)}
	existing := metav1.Condition{
		Type:   aimv1alpha1.AIMServiceConditionAdapterLoadObserved,
		Status: metav1.ConditionTrue,
		Reason: aimv1alpha1.AIMServiceReasonObservationComplete,
	}
	tests := []struct {
		name        string
		adapters    []Observation
		served      ServedModelObservation
		existing    []metav1.Condition
		wantStatus  metav1.ConditionStatus
		wantReason  string
		wantMessage []string
	}{
		{
			name:        "every ready replica answered",
			adapters:    staged,
			served:      completeObservation(2, map[string]int{testLoraA: 1}),
			wantStatus:  metav1.ConditionTrue,
			wantReason:  aimv1alpha1.AIMServiceReasonObservationComplete,
			wantMessage: []string{"(2)"},
		},
		{
			name:        "a ready replica did not answer",
			adapters:    staged,
			served:      failedObservation(2, 1),
			wantStatus:  metav1.ConditionFalse,
			wantReason:  aimv1alpha1.AIMServiceReasonReplicasUnreachable,
			wantMessage: []string{"1 of 2", "replica-b: query models: HTTP 503", servedModelsUnreachableBound.String()},
		},
		{
			name:       "no ready replica",
			adapters:   staged,
			served:     completeObservation(0, map[string]int{}),
			wantStatus: metav1.ConditionFalse,
			wantReason: aimv1alpha1.AIMServiceReasonNoReadyReplicas,
		},
		{
			name:       "a cycle without an observation leaves the condition",
			adapters:   staged,
			existing:   []metav1.Condition{existing},
			wantStatus: metav1.ConditionTrue,
			wantReason: aimv1alpha1.AIMServiceReasonObservationComplete,
		},
		{
			name:     "no staged adapter removes the condition",
			adapters: []Observation{{Name: testLoraA, State: aimv1alpha1.AdapterStateDownloading}},
			served:   completeObservation(1, map[string]int{}),
			existing: []metav1.Condition{existing},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cm := controllerutils.NewConditionManager(tt.existing)

			DecorateStatus(&aimv1alpha1.AIMServiceStatus{}, cm, State{Adapters: tt.adapters, ServedModels: tt.served})

			got := cm.Get(aimv1alpha1.AIMServiceConditionAdapterLoadObserved)
			if tt.wantReason == "" {
				if got != nil {
					t.Fatalf("condition = %+v, want none", got)
				}
				return
			}
			if got == nil || got.Status != tt.wantStatus || got.Reason != tt.wantReason {
				t.Fatalf("condition = %+v, want %s/%s", got, tt.wantStatus, tt.wantReason)
			}
			for _, part := range tt.wantMessage {
				if !strings.Contains(got.Message, part) {
					t.Fatalf("message %q does not contain %q", got.Message, part)
				}
			}
		})
	}
	if strings.HasSuffix(aimv1alpha1.AIMServiceConditionAdapterLoadObserved, controllerutils.ComponentConditionSuffix) {
		t.Fatal("AdapterLoadObserved must not end in the component suffix that feeds Ready")
	}
}

// decorateCycle runs one status decoration against the previous status and
// returns the new status, its conditions, and the log lines and events the
// pipeline emits for the condition transitions.
func decorateCycle(
	t *testing.T,
	previous aimv1alpha1.AIMServiceStatus,
	st State,
) (aimv1alpha1.AIMServiceStatus, []string, []string) {
	t.Helper()
	status := *previous.DeepCopy()
	cm := controllerutils.NewConditionManager(status.Conditions)
	DecorateStatus(&status, cm, st)
	status.Conditions = cm.Conditions()

	var lines []string
	ctx := logf.IntoContext(context.Background(), funcr.New(func(_, args string) {
		lines = append(lines, args)
	}, funcr.Options{}))
	recorder := record.NewFakeRecorder(10)
	transitions := controllerutils.DiffConditionTransitions(previous.Conditions, status.Conditions)
	controllerutils.EmitConditionLogs(ctx, transitions, cm)
	controllerutils.EmitConditionTransitions(recorder, &aimv1alpha2.AIMService{}, transitions, cm)
	close(recorder.Events)
	var events []string
	for event := range recorder.Events {
		events = append(events, event)
	}
	return status, lines, events
}

func TestAdapterLoadObservedIsReportedOncePerTransition(t *testing.T) {
	previous := aimv1alpha1.AIMServiceStatus{
		Adapters: []aimv1alpha1.AIMServiceAdapterStatus{adapterStatus(testLoraA, aimv1alpha1.AdapterStateLoaded, "2/2")},
		Conditions: []metav1.Condition{{
			Type:               aimv1alpha1.AIMServiceConditionAdapterLoadObserved,
			Status:             metav1.ConditionTrue,
			Reason:             aimv1alpha1.AIMServiceReasonObservationComplete,
			Message:            "Every ready serving replica (2) returned its served models",
			LastTransitionTime: metav1.NewTime(time.Unix(10, 0)),
		}},
	}
	failing := State{Adapters: []Observation{stagedObservation(testLoraA)}, ServedModels: failedObservation(2, 1)}

	first, lines, events := decorateCycle(t, previous, failing)
	if len(lines) != 1 || !strings.Contains(lines[0], `"level"=0`) || !strings.Contains(lines[0], aimv1alpha1.AIMServiceReasonReplicasUnreachable) {
		t.Fatalf("first failing poll logged %v, want one info line", lines)
	}
	if len(events) != 1 || !strings.HasPrefix(events[0], corev1.EventTypeWarning) {
		t.Fatalf("first failing poll emitted %v, want one Warning event", events)
	}

	second, lines, events := decorateCycle(t, first, failing)
	if len(lines) != 0 || len(events) != 0 {
		t.Fatalf("an identical failing poll logged %v and emitted %v, want nothing", lines, events)
	}
	if !equality.Semantic.DeepEqual(first, second) {
		t.Fatalf("an identical failing poll changed status:\nfirst:  %+v\nsecond: %+v", first, second)
	}

	recovered := State{Adapters: failing.Adapters, ServedModels: completeObservation(2, map[string]int{testLoraA: 2})}
	_, lines, events = decorateCycle(t, second, recovered)
	if len(lines) != 1 || len(events) != 0 {
		t.Fatalf("recovery logged %v and emitted %v, want one info line and no event", lines, events)
	}
}

func TestDecorateStatusKeepsLastObservedUntilTheEntryChanges(t *testing.T) {
	tests := []struct {
		name   string
		state  aimv1alpha1.AIMAdapterState
		served ServedModelObservation
	}{
		{name: "Pending", state: aimv1alpha1.AdapterStatePending},
		{name: "Downloading", state: aimv1alpha1.AdapterStateDownloading},
		{name: "Downloaded", state: aimv1alpha1.AdapterStateDownloaded, served: completeObservation(2, map[string]int{testLoraA: 1})},
		{name: "Loaded", state: aimv1alpha1.AdapterStateDownloaded, served: completeObservation(2, map[string]int{testLoraA: 2})},
		{name: "Failed", state: aimv1alpha1.AdapterStateFailed},
		{name: "Deleting", state: aimv1alpha1.AdapterStateDeleting},
	}
	old := metav1.NewTime(time.Unix(50, 0))
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adapter := stagedObservation(testLoraA)
			adapter.State = tt.state
			st := State{Adapters: []Observation{adapter}, ServedModels: tt.served}
			status := &aimv1alpha1.AIMServiceStatus{}
			DecorateStatus(status, nil, st)
			want := status.Adapters[0]
			if want.LastObserved == nil {
				t.Fatal("the first report must set lastObserved")
			}
			status.Adapters[0].LastObserved = old.DeepCopy()

			for range 3 {
				repeated := st
				repeated.ServedModels.ObservedAt = metav1.NewTime(time.Unix(200, 0))
				DecorateStatus(status, nil, repeated)
				if got := status.Adapters[0].LastObserved; got == nil || !got.Equal(&old) {
					t.Fatalf("an unchanged %s entry moved lastObserved to %v", want.State, got)
				}
			}

			changed := st
			changed.Adapters = []Observation{adapter}
			changed.Adapters[0].LastError = "changed"
			DecorateStatus(status, nil, changed)
			if got := status.Adapters[0].LastObserved; got == nil || got.Equal(&old) {
				t.Fatalf("a changed %s entry kept lastObserved %v", want.State, got)
			}
		})
	}
}
