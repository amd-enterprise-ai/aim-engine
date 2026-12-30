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
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/serving"
)

const (
	servedModelsResponseLimit = 1 << 20 // 1 MiB

	// One replica's request is bounded by the dial and request timeouts, and
	// a whole observation by servedModelsFetchTimeout, so replicas that drop
	// packets hold an AIMService reconcile worker for about a second.
	servedModelsDialTimeout    = 500 * time.Millisecond
	servedModelsRequestTimeout = time.Second
	servedModelsFetchTimeout   = time.Second

	// servedModelsMaxConcurrentRequests caps the parallel requests of one
	// observation. Replicas beyond it are queried as earlier requests finish,
	// within the same deadline.
	servedModelsMaxConcurrentRequests = 32
	servedModelsFailureSamples        = 3

	// servedModelsPollInterval applies while the observation fails or a staged
	// adapter is missing from a ready replica; servedModelsSafetyPollInterval
	// once every ready replica lists every staged adapter, to notice an
	// adapter unloaded in the inference engine.
	servedModelsPollInterval       = 30 * time.Second
	servedModelsSafetyPollInterval = 5 * time.Minute
	// servedModelsPollJitterRangeSeconds spreads poll intervals over
	// base ± range/2 seconds.
	servedModelsPollJitterRangeSeconds = 11

	// servedModelsReuseWindow is shorter than the shortest poll interval, so a
	// scheduled poll always queries the replicas, while reconciles triggered by
	// other watch events within the window reuse the last observation.
	servedModelsReuseWindow = 20 * time.Second

	// servedModelsUnreachableBound is how long staged adapters keep their last
	// reported load state while ready replicas fail to return their served
	// models.
	servedModelsUnreachableBound = 5 * time.Minute

	servingPortName = "http"
)

var errNotQueried = errors.New("not queried before the observation deadline")

// ServedModelLister returns the model IDs that one serving replica currently
// serves.
type ServedModelLister interface {
	ListModels(ctx context.Context, pod *corev1.Pod) ([]string, error)
}

// HTTPServedModelLister queries the OpenAI-compatible /v1/models endpoint of
// the inference container directly on each pod, so every replica is observed
// on its own; the Service would answer from an arbitrary replica. Redirects are
// returned unfollowed, so the serving image cannot send the operator's requests
// elsewhere. Build it with NewHTTPServedModelLister.
type HTTPServedModelLister struct {
	client *http.Client
}

// NewHTTPServedModelLister returns a lister shared by all AIMService
// reconciles. Its transport keeps idle connections between polls and honours
// the operator's proxy environment variables.
func NewHTTPServedModelLister() HTTPServedModelLister {
	return newHTTPServedModelLister(http.ProxyFromEnvironment)
}

// newHTTPServedModelLister routes requests through proxy and logs, once per
// lister, the first request that goes through a proxy. Only the proxy host is
// logged, as the proxy URL can carry credentials.
func newHTTPServedModelLister(proxy func(*http.Request) (*url.URL, error)) HTTPServedModelLister {
	var proxyLogOnce sync.Once
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: servedModelsDialTimeout, KeepAlive: 30 * time.Second}).DialContext
	transport.Proxy = func(req *http.Request) (*url.URL, error) {
		proxyURL, err := proxy(req)
		if proxyURL != nil {
			proxyLogOnce.Do(func() {
				log.FromContext(req.Context()).Info(
					"/v1/models requests to serving pods go through an HTTP proxy; add the pod IP range to NO_PROXY unless this is intended",
					"proxyHost", proxyURL.Host, "podAddress", req.URL.Host)
			})
		}
		return proxyURL, err
	}
	return HTTPServedModelLister{client: &http.Client{
		Timeout:   servedModelsRequestTimeout,
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
}

// ListModels returns the model IDs in the pod's /v1/models response. Any
// non-2xx response, including an unfollowed redirect, is an error.
func (l HTTPServedModelLister) ListModels(ctx context.Context, pod *corev1.Pod) ([]string, error) {
	if l.client == nil {
		return nil, errors.New("served-model lister has no HTTP client")
	}
	if pod == nil || pod.Status.PodIP == "" {
		return nil, errors.New("serving pod has no IP")
	}

	endpoint := "http://" + net.JoinHostPort(pod.Status.PodIP, strconv.Itoa(int(servingPort(pod)))) + "/v1/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("build models request: %w", err)
	}

	resp, err := l.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("query models: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return nil, fmt.Errorf("query models: HTTP %d", resp.StatusCode)
	}

	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, servedModelsResponseLimit)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode models response: %w", err)
	}

	models := make([]string, 0, len(payload.Data))
	for _, model := range payload.Data {
		if model.ID != "" {
			models = append(models, model.ID)
		}
	}
	return models, nil
}

// servingPort returns the port the inference container of an InferenceService
// predictor pod or an LLMInferenceService workload pod serves on: its port
// named http, else its first declared port, else constants.DefaultHTTPPort.
func servingPort(pod *corev1.Pod) int32 {
	for _, container := range pod.Spec.Containers {
		if container.Name != constants.ContainerKServe && container.Name != serving.LLMInferenceServiceContainerName {
			continue
		}
		for _, port := range container.Ports {
			if port.Name == servingPortName {
				return port.ContainerPort
			}
		}
		if len(container.Ports) > 0 {
			return container.Ports[0].ContainerPort
		}
	}
	return constants.DefaultHTTPPort
}

// ServedModelObservation aggregates one round of /v1/models requests across
// the ready serving replicas. Fetched reports that the round ran. Complete
// reports that every ready replica answered; a service without a ready replica
// is complete with zero Replicas. Load state changes only on a complete
// observation, so a failed request is never reported as an unloaded adapter.
type ServedModelObservation struct {
	Fetched        bool
	Complete       bool
	ObservedAt     metav1.Time
	Replicas       int
	FailedReplicas int
	// Failures holds up to servedModelsFailureSamples "<pod>: <error>" entries,
	// ordered by pod name.
	Failures []string
	// LoadedReplicas counts, per served model ID, the replicas that list it.
	LoadedReplicas map[string]int
}

// FetchServedModels lists the models each ready serving replica serves. A nil
// lister yields an unfetched observation, so no request is sent.
func FetchServedModels(ctx context.Context, lister ServedModelLister, pods *corev1.PodList) ServedModelObservation {
	if lister == nil {
		return ServedModelObservation{}
	}
	replicas := readyServingPods(pods)
	observation := ServedModelObservation{
		Fetched:        true,
		Replicas:       len(replicas),
		LoadedReplicas: map[string]int{},
	}
	for i, result := range listServedModels(ctx, lister, replicas) {
		if result.err != nil {
			observation.FailedReplicas++
			if len(observation.Failures) < servedModelsFailureSamples {
				observation.Failures = append(observation.Failures, replicas[i].Name+": "+failureText(result.err))
			}
			continue
		}
		countServedModels(observation.LoadedReplicas, result.models)
	}
	if observation.FailedReplicas == 0 {
		observation.Complete = true
		observation.ObservedAt = metav1.Now()
	}
	return observation
}

// failureText returns err's message without the local address of a failed
// connection. That address carries a new ephemeral port on every request, so
// it would change the ReplicasUnreachable message, and rewrite status, on
// every poll of the same failure.
func failureText(err error) string {
	text := err.Error()
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Source != nil {
		withoutSource := *opErr
		withoutSource.Source = nil
		text = strings.Replace(text, opErr.Error(), withoutSource.Error(), 1)
	}
	return text
}

type replicaModels struct {
	models []string
	err    error
}

// listServedModels queries the replicas concurrently, at most
// servedModelsMaxConcurrentRequests at a time, within servedModelsFetchTimeout.
// A replica not queried before the deadline fails with errNotQueried.
func listServedModels(ctx context.Context, lister ServedModelLister, replicas []*corev1.Pod) []replicaModels {
	results := make([]replicaModels, len(replicas))
	if len(replicas) == 0 {
		return results
	}
	for i := range results {
		results[i].err = errNotQueried
	}

	fetchCtx, cancel := context.WithTimeout(ctx, servedModelsFetchTimeout)
	defer cancel()

	next := make(chan int)
	var wg sync.WaitGroup
	for range min(len(replicas), servedModelsMaxConcurrentRequests) {
		wg.Go(func() {
			for i := range next {
				if fetchCtx.Err() != nil {
					continue
				}
				models, err := lister.ListModels(fetchCtx, replicas[i])
				results[i] = replicaModels{models: models, err: err}
			}
		})
	}
dispatch:
	for i := range replicas {
		select {
		case next <- i:
		case <-fetchCtx.Done():
			break dispatch
		}
	}
	close(next)
	wg.Wait()
	return results
}

// countServedModels adds one replica's served models to counts, counting a
// model the replica lists twice once.
func countServedModels(counts map[string]int, models []string) {
	seen := make(map[string]struct{}, len(models))
	for _, modelID := range models {
		if _, duplicate := seen[modelID]; duplicate {
			continue
		}
		seen[modelID] = struct{}{}
		counts[modelID]++
	}
}

// readyServingPods returns the running, ready, addressable pods that are not
// being deleted, ordered by name.
func readyServingPods(pods *corev1.PodList) []*corev1.Pod {
	if pods == nil {
		return nil
	}

	ready := make([]*corev1.Pod, 0, len(pods.Items))
	for i := range pods.Items {
		pod := &pods.Items[i]
		if pod.DeletionTimestamp != nil ||
			pod.Status.Phase != corev1.PodRunning ||
			pod.Status.PodIP == "" ||
			!podReady(pod) {
			continue
		}
		ready = append(ready, pod)
	}
	slices.SortFunc(ready, func(a, b *corev1.Pod) int { return strings.Compare(a.Name, b.Name) })
	return ready
}

func podReady(pod *corev1.Pod) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return false
}

// RecentServedModels keeps each service's latest observation for
// servedModelsReuseWindow, so reconciles triggered by other watch events reuse
// it instead of querying the replicas again. An observation is reused only
// while the set of ready replicas is unchanged. Entries older than the window
// are dropped whenever one is stored, which bounds the entries to the services
// observed within one window. The zero value is ready to use and safe for
// concurrent use.
type RecentServedModels struct {
	mu      sync.Mutex
	entries map[types.UID]recentObservation
}

type recentObservation struct {
	replicas    string
	fetchedAt   time.Time
	observation ServedModelObservation
}

// Fetch returns the service's observation from within the reuse window when
// its ready replicas are unchanged, and otherwise fetches and keeps a new one.
func (r *RecentServedModels) Fetch(
	ctx context.Context,
	lister ServedModelLister,
	service types.UID,
	pods *corev1.PodList,
) ServedModelObservation {
	replicas := readyReplicasKey(pods)
	if observation, ok := r.lookup(service, replicas); ok {
		return observation
	}
	observation := FetchServedModels(ctx, lister, pods)
	r.store(service, recentObservation{replicas: replicas, fetchedAt: time.Now(), observation: observation})
	return observation
}

func (r *RecentServedModels) lookup(service types.UID, replicas string) (ServedModelObservation, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[service]
	if !ok || entry.replicas != replicas || time.Since(entry.fetchedAt) >= servedModelsReuseWindow {
		return ServedModelObservation{}, false
	}
	return entry.observation, true
}

func (r *RecentServedModels) store(service types.UID, entry recentObservation) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = map[types.UID]recentObservation{}
	}
	for uid, existing := range r.entries {
		if time.Since(existing.fetchedAt) >= servedModelsReuseWindow {
			delete(r.entries, uid)
		}
	}
	r.entries[service] = entry
}

// readyReplicasKey identifies the ready serving replicas and their addresses.
func readyReplicasKey(pods *corev1.PodList) string {
	var key strings.Builder
	for _, pod := range readyServingPods(pods) {
		fmt.Fprintf(&key, "%s/%s/%s/%d,", pod.Name, pod.UID, pod.Status.PodIP, servingPort(pod))
	}
	return key.String()
}

// ShouldFetchServedModels reports whether status records a staged adapter
// whose load state the served models can confirm. The reconcile that first
// records Downloaded is followed by the one its status write triggers.
func ShouldFetchServedModels(service *aimv1alpha2.AIMService) bool {
	for _, adapter := range service.Status.Adapters {
		if adapter.State == aimv1alpha1.AdapterStateDownloaded ||
			adapter.State == aimv1alpha1.AdapterStateLoaded {
			return true
		}
	}
	return false
}

// ServedModelPollRequeueAfter returns when to fetch the served models again,
// or 0 when there is nothing to poll: no adapter is staged, no observation ran
// this cycle, or no serving replica is ready, in which case pod watches trigger
// the next reconcile. It polls every servedModelsPollInterval while the
// observation fails or a staged adapter is missing from a ready replica, and
// every servedModelsSafetyPollInterval once every ready replica lists every
// staged adapter. While replicas have been unreachable since an earlier cycle,
// it requeues no later than the deadline at which their last reported load
// state expires. Intervals are offset by up to ±5 s, derived from the service
// UID, so services do not poll in step.
func ServedModelPollRequeueAfter(service *aimv1alpha2.AIMService, st State, now time.Time) time.Duration {
	observation := st.ServedModels
	if !observation.Fetched || observation.Replicas == 0 || !hasStagedAdapter(st) {
		return 0
	}
	if observation.Complete && everyReplicaServesStagedAdapters(st) {
		return servedModelsSafetyPollInterval + pollJitter(service)
	}
	requeue := servedModelsPollInterval + pollJitter(service)
	if observation.Complete {
		return requeue
	}
	loadObserved := meta.FindStatusCondition(service.Status.Conditions, aimv1alpha1.AIMServiceConditionAdapterLoadObserved)
	if deadline, ok := loadStateDeadline(loadObserved); ok {
		if untilDeadline := deadline.Sub(now); untilDeadline > 0 && untilDeadline < requeue {
			return untilDeadline
		}
	}
	return requeue
}

// pollJitter derives an offset in base ± servedModelsPollJitterRangeSeconds/2
// seconds from the service UID.
func pollJitter(service *aimv1alpha2.AIMService) time.Duration {
	key := string(service.UID)
	if key == "" {
		key = service.Namespace + "/" + service.Name
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(key))
	offset := int64(hash.Sum32()%servedModelsPollJitterRangeSeconds) - servedModelsPollJitterRangeSeconds/2
	return time.Duration(offset) * time.Second
}

// statusAdapters are the adapters status.adapters describes: those on the
// recorded adapter disk while a move is held, otherwise those on the resolved
// one.
func (st State) statusAdapters() []Observation {
	if st.HeldAdapterDiskPVC != "" {
		return st.RecordedAdapters
	}
	return st.Adapters
}

func hasStagedAdapter(st State) bool {
	for _, adapter := range st.statusAdapters() {
		if adapter.State == aimv1alpha1.AdapterStateDownloaded {
			return true
		}
	}
	return false
}

func everyReplicaServesStagedAdapters(st State) bool {
	for _, adapter := range st.statusAdapters() {
		if adapter.State == aimv1alpha1.AdapterStateDownloaded &&
			st.ServedModels.LoadedReplicas[adapter.AdapterPath] < st.ServedModels.Replicas {
			return false
		}
	}
	return true
}

// setLoadObservedCondition reports whether the served-model observation
// reached every ready serving replica, and returns the resulting condition.
// The condition is removed while no adapter is staged, and left unchanged in a
// cycle without an observation. It never participates in Ready.
func setLoadObservedCondition(cm *controllerutils.ConditionManager, st State) *metav1.Condition {
	if cm == nil {
		return nil
	}
	if !hasStagedAdapter(st) {
		cm.Delete(aimv1alpha1.AIMServiceConditionAdapterLoadObserved)
		return nil
	}
	observation := st.ServedModels
	switch {
	case !observation.Fetched:
	case observation.Replicas == 0:
		cm.MarkFalse(aimv1alpha1.AIMServiceConditionAdapterLoadObserved, aimv1alpha1.AIMServiceReasonNoReadyReplicas,
			"No serving replica is ready, so no staged adapter is reported Loaded",
			controllerutils.Silent(), controllerutils.WithInfoLog())
	case observation.Complete:
		cm.MarkTrue(aimv1alpha1.AIMServiceConditionAdapterLoadObserved, aimv1alpha1.AIMServiceReasonObservationComplete,
			fmt.Sprintf("Every ready serving replica (%d) returned its served models", observation.Replicas),
			controllerutils.Silent(), controllerutils.WithInfoLog())
	default:
		cm.MarkFalse(aimv1alpha1.AIMServiceConditionAdapterLoadObserved, aimv1alpha1.AIMServiceReasonReplicasUnreachable,
			replicasUnreachableMessage(observation), controllerutils.AsUserWarning())
	}
	return cm.Get(aimv1alpha1.AIMServiceConditionAdapterLoadObserved)
}

// replicasUnreachableMessage names the failed replica count and the first
// failure by pod name, so identical failing polls produce the same message.
func replicasUnreachableMessage(observation ServedModelObservation) string {
	firstFailure := ""
	if len(observation.Failures) > 0 {
		firstFailure = ": " + observation.Failures[0]
	}
	return fmt.Sprintf(
		"%d of %d ready serving replicas did not return their served models%s. Staged adapters keep their last reported load state for up to %s",
		observation.FailedReplicas, observation.Replicas, firstFailure, servedModelsUnreachableBound)
}

// loadStateDeadline returns when staged adapters stop keeping their last
// reported load state, if loadObserved reports unreachable replicas.
func loadStateDeadline(loadObserved *metav1.Condition) (time.Time, bool) {
	if loadObserved == nil ||
		loadObserved.Status != metav1.ConditionFalse ||
		loadObserved.Reason != aimv1alpha1.AIMServiceReasonReplicasUnreachable {
		return time.Time{}, false
	}
	return loadObserved.LastTransitionTime.Add(servedModelsUnreachableBound), true
}

// foldServedModels sets the load state of a staged adapter's status entry. A
// complete observation records loaded/ready replicas and reports Loaded when
// every ready replica lists the adapter; with no ready replica the adapter is
// Downloaded without loadedReplicas. Otherwise the previous load state of the
// same adapter path is kept while keepLoadState holds.
func foldServedModels(
	item *aimv1alpha1.AIMServiceAdapterStatus,
	old *aimv1alpha1.AIMServiceAdapterStatus,
	observation ServedModelObservation,
	keepLoadState bool,
) {
	switch {
	case observation.Complete:
		item.LastObserved = observation.ObservedAt.DeepCopy()
		if observation.Replicas == 0 {
			return
		}
		loaded := observation.LoadedReplicas[item.AdapterPath]
		item.LoadedReplicas = fmt.Sprintf("%d/%d", loaded, observation.Replicas)
		if loaded == observation.Replicas {
			item.State = aimv1alpha1.AdapterStateLoaded
		}
	case keepLoadState && old != nil && old.AdapterPath == item.AdapterPath:
		item.LoadedReplicas = old.LoadedReplicas
		if old.State == aimv1alpha1.AdapterStateLoaded {
			item.State = aimv1alpha1.AdapterStateLoaded
		}
	}
}
