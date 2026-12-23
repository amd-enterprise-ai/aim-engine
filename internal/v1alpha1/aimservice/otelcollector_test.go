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
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	servingv1beta1 "github.com/kserve/kserve/pkg/apis/serving/v1beta1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	fakediscovery "k8s.io/client-go/discovery/fake"
	clienttesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
)

const otelTestServiceUID = types.UID("service-uid")

// autoscaledService returns a warm autoscaled service with the given user
// metrics.
func autoscaledService(metrics ...aimv1alpha1.AIMServiceMetricsSpec) *aimv1alpha2.AIMService {
	service := NewService("svc").Build()
	service.UID = otelTestServiceUID
	service.Spec.MinReplicas = ptr.To(int32(1))
	service.Spec.MaxReplicas = ptr.To(int32(3))
	service.Spec.AutoScaling = &aimv1alpha1.AIMServiceAutoScaling{Metrics: metrics}
	return service
}

func podMetric(query string, names ...string) aimv1alpha1.AIMServiceMetricsSpec {
	metric := validVLLMMetric()
	metric.PodMetric.Metric.Query = query
	metric.PodMetric.Metric.MetricNames = names
	return metric
}

func otelCollectorNames(t *testing.T, service *aimv1alpha2.AIMService) (deploymentName, isvcName string) {
	t.Helper()
	isvcName, err := GenerateInferenceServiceName(service.Name, service.Namespace)
	if err != nil {
		t.Fatalf("GenerateInferenceServiceName: %v", err)
	}
	return isvcName + constants.PredictorServiceSuffix, isvcName
}

func TestManagesPredictorOTelCollector(t *testing.T) {
	collector := func(provider aimv1alpha1.AIMPodMetricsCollectorProvider) *aimv1alpha1.AIMPodMetricsCollectorConfig {
		return &aimv1alpha1.AIMPodMetricsCollectorConfig{Provider: provider}
	}
	runtimeConfig := func(provider aimv1alpha1.AIMPodMetricsCollectorProvider) *aimv1alpha1.AIMRuntimeConfigCommon {
		return &aimv1alpha1.AIMRuntimeConfigCommon{
			AIMServiceRuntimeConfig: aimv1alpha1.AIMServiceRuntimeConfig{PodMetricsCollector: collector(provider)},
		}
	}
	aimEngine := aimv1alpha1.AIMPodMetricsCollectorProviderAIMEngine
	kserve := aimv1alpha1.AIMPodMetricsCollectorProviderKServe

	tests := []struct {
		name          string
		serviceConfig *aimv1alpha1.AIMPodMetricsCollectorConfig
		runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon
		want          bool
	}{
		{name: "unset defaults to KServe"},
		{name: "runtime config selects AIMEngine", runtimeConfig: runtimeConfig(aimEngine), want: true},
		{name: "runtime config selects KServe", runtimeConfig: runtimeConfig(kserve)},
		{name: "runtime config without a provider defaults to KServe", runtimeConfig: runtimeConfig("")},
		{name: "service selects AIMEngine", serviceConfig: collector(aimEngine), want: true},
		{name: "service overrides the runtime config", serviceConfig: collector(kserve), runtimeConfig: runtimeConfig(aimEngine)},
		{name: "service without a provider inherits the runtime config", serviceConfig: collector(""), runtimeConfig: runtimeConfig(aimEngine), want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			service := autoscaledService(validVLLMMetric())
			service.Spec.PodMetricsCollector = tt.serviceConfig
			if got := managesPredictorOTelCollector(service, tt.runtimeConfig); got != tt.want {
				t.Errorf("managesPredictorOTelCollector = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOTelCollectorMetricNames(t *testing.T) {
	scaleToZeroOnly := NewService("svc").Build()
	scaleToZeroOnly.Spec.MinReplicas = ptr.To(int32(0))
	scaleToZeroOnly.Spec.MaxReplicas = ptr.To(int32(3))

	noTarget := podMetric("q", "m")
	noTarget.PodMetric.Target = nil

	tests := []struct {
		name      string
		service   *aimv1alpha2.AIMService
		wantNames []string
	}{
		{
			name:    "fixed replicas",
			service: NewService("svc").Build(),
		},
		{
			name:    "scale-to-zero without user metrics",
			service: scaleToZeroOnly,
		},
		{
			name:    "metric without a target yields no trigger",
			service: autoscaledService(noTarget),
		},
		{
			name:      "declared names are forwarded",
			service:   autoscaledService(podMetric("vllm:num_requests_running", "vllm:num_requests_running")),
			wantNames: []string{"vllm:num_requests_running"},
		},
		{
			name:    "a query-only metric forwards nothing",
			service: autoscaledService(podMetric("vllm:num_requests_running")),
		},
		{
			name:      "only declared names are forwarded, not the queried metric",
			service:   autoscaledService(podMetric("a", "b")),
			wantNames: []string{"b"},
		},
		{
			name: "names across metrics are deduplicated",
			service: autoscaledService(
				podMetric("a", "a", "b"),
				podMetric("b", "b", "c"),
			),
			wantNames: []string{"a", "b", "c"},
		},
		{
			name: "a query-only metric next to a declared one",
			service: autoscaledService(
				podMetric("a", "a"),
				podMetric(`sum(rate(vllm:request_success_total[1m]))`),
			),
			wantNames: []string{"a"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if names := otelCollectorMetricNames(tt.service); !reflect.DeepEqual(names, tt.wantNames) {
				t.Errorf("names = %v, want %v", names, tt.wantNames)
			}
		})
	}
}

func TestQueryOnlyMetrics(t *testing.T) {
	noTarget := podMetric("q")
	noTarget.PodMetric.Target = nil
	service := autoscaledService(
		podMetric("a", "a"),
		podMetric("vllm:num_requests_running"),
		noTarget,
		podMetric(`sum(rate(vllm:request_success_total[1m]))`),
	)
	if got, want := queryOnlyMetrics(service), []int{1, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("queryOnlyMetrics = %v, want %v", got, want)
	}
	if got := queryOnlyMetrics(NewService("svc").Build()); got != nil {
		t.Errorf("fixed-replica service: queryOnlyMetrics = %v, want none", got)
	}
}

func TestBuildOTelCollector(t *testing.T) {
	if got := buildOTelCollector(NewService("svc").Build(), "svc-predictor"); got != nil {
		t.Fatalf("fixed-replica service must not get a collector, got %v", got.Object)
	}

	service := autoscaledService(podMetric("vllm:num_requests_running", "vllm:num_requests_running"))
	collector := buildOTelCollector(service, "isvc-predictor")
	if collector == nil {
		t.Fatal("expected a collector")
	}
	if collector.GroupVersionKind() != openTelemetryCollectorGVK {
		t.Errorf("GVK = %v", collector.GroupVersionKind())
	}
	if collector.GetName() != "isvc-predictor" || collector.GetNamespace() != service.Namespace {
		t.Errorf("key = %s/%s", collector.GetNamespace(), collector.GetName())
	}
	if got := collector.GetLabels()[constants.LabelService]; got != "svc" {
		t.Errorf("service label = %q", got)
	}
	if mode, _, _ := unstructured.NestedString(collector.Object, "spec", "mode"); mode != "sidecar" {
		t.Errorf("mode = %q", mode)
	}

	// Only the container-level settings of Pod Security restricted: the
	// non-root user and the seccomp profile come from the predictor's Pod
	// security context, and OpenShift's anyuid SCC refuses a seccomp profile.
	securityContext := mustNestedMap(t, collector.Object, "spec", "securityContext")
	wantSecurityContext := map[string]interface{}{
		"allowPrivilegeEscalation": false,
		"capabilities":             map[string]interface{}{"drop": []interface{}{"ALL"}},
	}
	if !reflect.DeepEqual(securityContext, wantSecurityContext) {
		t.Errorf("securityContext = %v, want %v", securityContext, wantSecurityContext)
	}

	config := mustNestedMap(t, collector.Object, "spec", "config")
	scrapeConfigs, _, _ := unstructured.NestedSlice(config, "receivers", "prometheus", "config", "scrape_configs")
	if len(scrapeConfigs) != 1 {
		t.Fatalf("scrape_configs = %v", scrapeConfigs)
	}
	targets, _, _ := unstructured.NestedStringSlice(
		scrapeConfigs[0].(map[string]interface{})["static_configs"].([]interface{})[0].(map[string]interface{}),
		"targets",
	)
	if !reflect.DeepEqual(targets, []string{"localhost:" + constants.DefaultPrometheusPort}) {
		t.Errorf("scrape targets = %v", targets)
	}
	if endpoint, _, _ := unstructured.NestedString(config, "exporters", "otlp", "endpoint"); endpoint != constants.DefaultKEDAOTelReceiverEndpoint {
		t.Errorf("exporter endpoint = %q", endpoint)
	}
	filterNames, _, _ := unstructured.NestedStringSlice(config, "processors", "filter/metrics", "metrics", "include", "metric_names")
	if !reflect.DeepEqual(filterNames, []string{"vllm:num_requests_running"}) {
		t.Errorf("filter metric names = %v", filterNames)
	}
	processors, _, _ := unstructured.NestedStringSlice(config, "service", "pipelines", "metrics", "processors")
	if !reflect.DeepEqual(processors, []string{"resourcedetection/env", "transform", "filter/metrics"}) {
		t.Errorf("pipeline processors = %v", processors)
	}
	if _, err := runtime.DefaultUnstructuredConverter.ToUnstructured(collector); err != nil {
		t.Errorf("collector is not serializable: %v", err)
	}
}

func TestBuildOTelCollector_NoneForQueryOnlyMetrics(t *testing.T) {
	service := autoscaledService(podMetric("vllm:num_requests_running"))
	if got := buildOTelCollector(service, "isvc-predictor"); got != nil {
		t.Errorf("a service whose metrics all omit metricNames must not get a collector, got %v", got.Object)
	}
}

func TestBuildOTelCollector_ReceiverEndpointEnvOverride(t *testing.T) {
	t.Setenv(constants.EnvAIMKEDAOTelReceiverEndpoint, "otel-receiver.metrics.svc:4317")
	service := autoscaledService(validVLLMMetric())
	endpoint, _, _ := unstructured.NestedString(
		buildOTelCollector(service, "isvc-predictor").Object,
		"spec", "config", "exporters", "otlp", "endpoint",
	)
	if endpoint != "otel-receiver.metrics.svc:4317" {
		t.Errorf("exporter endpoint = %q", endpoint)
	}
}

func TestPlanOTelCollector(t *testing.T) {
	service := autoscaledService(validVLLMMetric())
	fixed := NewService("svc").Build()
	fixed.UID = otelTestServiceUID
	collectorName, isvcName := otelCollectorNames(t, service)

	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	notFound := apierrors.NewNotFound(schema.GroupResource{Group: "opentelemetry.io", Resource: "opentelemetrycollectors"}, collectorName)
	terminating := func(owner metav1.OwnerReference, deletedAgo time.Duration) controllerutils.FetchResult[*metav1.PartialObjectMetadata] {
		obj := newOTelCollectorMetadata()
		obj.Name = collectorName
		obj.Namespace = service.Namespace
		obj.OwnerReferences = []metav1.OwnerReference{owner}
		if deletedAgo >= 0 {
			obj.DeletionTimestamp = ptr.To(metav1.NewTime(now.Add(-deletedAgo)))
		}
		return controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Value: obj}
	}
	collector := func(owner metav1.OwnerReference) controllerutils.FetchResult[*metav1.PartialObjectMetadata] {
		return terminating(owner, -1)
	}
	kserveOwner := metav1.OwnerReference{
		APIVersion: servingv1beta1.SchemeGroupVersion.String(),
		Kind:       "InferenceService",
		Name:       isvcName,
		UID:        "isvc-uid",
		Controller: ptr.To(true),
	}
	aimOwner := metav1.OwnerReference{
		APIVersion: "aim.eai.amd.com/v1alpha2",
		Kind:       "AIMService",
		Name:       service.Name,
		UID:        otelTestServiceUID,
		Controller: ptr.To(true),
	}
	foreignOwner := metav1.OwnerReference{
		APIVersion: "example.com/v1",
		Kind:       "Other",
		Name:       "other",
		UID:        "other-uid",
		Controller: ptr.To(true),
	}

	isvc := func(declaresMetrics bool) controllerutils.FetchResult[*servingv1beta1.InferenceService] {
		obj := &servingv1beta1.InferenceService{ObjectMeta: metav1.ObjectMeta{Name: isvcName, Namespace: service.Namespace}}
		if declaresMetrics {
			obj.Spec.Predictor.AutoScaling = &servingv1beta1.AutoScalingSpec{
				Metrics: []servingv1beta1.MetricsSpec{{
					Type: servingv1beta1.PodMetricSourceType,
					PodMetric: &servingv1beta1.PodMetricSource{
						Metric: servingv1beta1.PodMetrics{
							Backend:     servingv1beta1.OpenTelemetryBackend,
							MetricNames: []string{"vllm:num_requests_running"},
						},
					},
				}},
			}
		}
		return controllerutils.FetchResult[*servingv1beta1.InferenceService]{Value: obj}
	}
	isvcNotFound := controllerutils.FetchResult[*servingv1beta1.InferenceService]{
		Error: apierrors.NewNotFound(schema.GroupResource{Group: "serving.kserve.io", Resource: "inferenceservices"}, isvcName),
	}
	transient := errors.New("connection refused")

	tests := []struct {
		name        string
		service     *aimv1alpha2.AIMService
		isvc        controllerutils.FetchResult[*servingv1beta1.InferenceService]
		observed    controllerutils.FetchResult[*metav1.PartialObjectMetadata]
		wantApply   bool
		wantDelete  bool
		wantRequeue time.Duration
	}{
		{
			name:      "first reconcile creates the collector",
			service:   service,
			isvc:      isvcNotFound,
			observed:  controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Error: notFound},
			wantApply: true,
		},
		{
			name:     "no collector needed and none present",
			service:  fixed,
			isvc:     isvc(false),
			observed: controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Error: notFound},
		},
		{
			name:     "collector fetch error",
			service:  service,
			isvc:     isvc(false),
			observed: controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Error: transient},
		},
		{
			name:     "InferenceService fetch error",
			service:  service,
			isvc:     controllerutils.FetchResult[*servingv1beta1.InferenceService]{Error: transient},
			observed: collector(kserveOwner),
		},
		{
			name:     "KServe still manages its collector",
			service:  service,
			isvc:     isvc(true),
			observed: collector(kserveOwner),
		},
		{
			name:        "handover deletes the KServe collector and waits",
			service:     service,
			isvc:        isvc(false),
			observed:    collector(kserveOwner),
			wantDelete:  true,
			wantRequeue: otelCollectorHandoverTimeout,
		},
		{
			name:       "KServe collector is removed when no longer needed",
			service:    fixed,
			isvc:       isvc(false),
			observed:   collector(kserveOwner),
			wantDelete: true,
		},
		{
			name:        "handover waits for the finalizer",
			service:     service,
			isvc:        isvc(false),
			observed:    terminating(kserveOwner, 30*time.Second),
			wantRequeue: otelCollectorHandoverTimeout - 30*time.Second,
		},
		{
			name:        "stuck handover is re-observed every recheck interval",
			service:     service,
			isvc:        isvc(false),
			observed:    terminating(kserveOwner, 10*time.Minute),
			wantRequeue: otelCollectorStuckRecheck,
		},
		{
			name:     "terminating collector that is no longer needed",
			service:  fixed,
			isvc:     isvc(false),
			observed: terminating(aimOwner, 30*time.Second),
		},
		{
			name:      "owned collector is kept up to date",
			service:   service,
			isvc:      isvc(false),
			observed:  collector(aimOwner),
			wantApply: true,
		},
		{
			name:       "owned collector is removed when no longer needed",
			service:    fixed,
			isvc:       isvc(false),
			observed:   collector(aimOwner),
			wantDelete: true,
		},
		{
			name:      "foreign collector surfaces through the apply conflict",
			service:   service,
			isvc:      isvc(false),
			observed:  collector(foreignOwner),
			wantApply: true,
		},
		{
			name:     "foreign collector is left alone when not needed",
			service:  fixed,
			isvc:     isvc(false),
			observed: collector(foreignOwner),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var plan controllerutils.PlanResult
			planOTelCollector(&plan, tt.service, collectorName, tt.isvc, tt.observed, now)

			if got := countOTelCollectors(plan.GetToApply()); got != 0 {
				t.Errorf("collectors in the fail-fast apply bucket = %d, want 0", got)
			}
			if got := countOTelCollectors(plan.GetToApplyWithForceBestEffort()); got != boolToInt(tt.wantApply) {
				t.Errorf("applied collectors = %d, want apply %v", got, tt.wantApply)
			}
			if got := countOTelCollectors(plan.GetToDelete()); got != boolToInt(tt.wantDelete) {
				t.Errorf("deleted collectors = %d, want delete %v", got, tt.wantDelete)
			}
			if got := plan.RequeueAfter; got != tt.wantRequeue {
				t.Errorf("requeueAfter = %v, want %v", got, tt.wantRequeue)
			}
		})
	}
}

func countOTelCollectors(objs []client.Object) int {
	count := 0
	for _, obj := range objs {
		if obj.GetObjectKind().GroupVersionKind() == openTelemetryCollectorGVK {
			count++
		}
	}
	return count
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestPlanOTelCollector_LLMInferenceServiceWorkload(t *testing.T) {
	service := autoscaledService(validVLLMMetric())
	notFound := apierrors.NewNotFound(schema.GroupResource{Group: "opentelemetry.io", Resource: "opentelemetrycollectors"}, "isvc-kserve")

	var plan controllerutils.PlanResult
	planOTelCollector(&plan, service, "isvc-kserve",
		controllerutils.FetchResult[*servingv1beta1.InferenceService]{},
		controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Error: notFound},
		time.Now())
	applied := plan.GetToApplyWithForceBestEffort()
	if len(applied) != 1 || applied[0].GetName() != "isvc-kserve" {
		t.Fatalf("expected the collector isvc-kserve, got %v", applied)
	}
}

func TestOTelCollectorPending(t *testing.T) {
	service := autoscaledService(validVLLMMetric())
	notFound := controllerutils.FetchResult[*metav1.PartialObjectMetadata]{
		Error: apierrors.NewNotFound(schema.GroupResource{Resource: "opentelemetrycollectors"}, "x"),
	}
	present := controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Value: newOTelCollectorMetadata()}
	terminatingObj := newOTelCollectorMetadata()
	terminatingObj.DeletionTimestamp = ptr.To(metav1.Now())
	terminating := controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Value: terminatingObj}
	fetchErr := controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Error: errors.New("boom")}

	tests := []struct {
		name     string
		service  *aimv1alpha2.AIMService
		observed controllerutils.FetchResult[*metav1.PartialObjectMetadata]
		want     bool
	}{
		{"not created yet", service, notFound, true},
		{"terminating", service, terminating, true},
		{"present", service, present, false},
		{"fetch error", service, fetchErr, false},
		{"not needed", NewService("svc").Build(), notFound, false},
		{"query-only metrics need none", autoscaledService(podMetric("vllm:num_requests_running")), notFound, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := otelCollectorPending(tt.service, tt.observed); got != tt.want {
				t.Errorf("otelCollectorPending = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestOTelCollectorComponentHealth(t *testing.T) {
	service := autoscaledService(validVLLMMetric())
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	notFound := controllerutils.FetchResult[*metav1.PartialObjectMetadata]{
		Error: apierrors.NewNotFound(schema.GroupResource{Resource: "opentelemetrycollectors"}, "x"),
	}

	if got := otelCollectorComponentHealth(NewService("svc").Build(), false, controllerutils.FetchResult[*metav1.PartialObjectMetadata]{}, true, now); got.Component != "" {
		t.Errorf("fixed-replica service must not report collector health, got %+v", got)
	}

	unavailable := otelCollectorComponentHealth(service, false, controllerutils.FetchResult[*metav1.PartialObjectMetadata]{}, true, now)
	if unavailable.Component != ComponentOpenTelemetryCollector {
		t.Fatalf("component = %q", unavailable.Component)
	}
	if unavailable.Reason != aimv1alpha1.AIMServiceReasonOpenTelemetryCollectorUnavailable {
		t.Errorf("reason = %q", unavailable.Reason)
	}
	if len(unavailable.Errors) != 1 {
		t.Fatalf("errors = %v", unavailable.Errors)
	}
	var stateErr controllerutils.StateEngineError
	if !errors.As(unavailable.Errors[0], &stateErr) || stateErr.Category() != controllerutils.ErrorCategoryInvalidSpec {
		t.Errorf("missing API must be an invalid-spec error, got %v", unavailable.Errors[0])
	}

	fetchErr := otelCollectorComponentHealth(service, true, controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Error: errors.New("boom")}, true, now)
	if fetchErr.Component != ComponentOpenTelemetryCollector || len(fetchErr.Errors) != 1 {
		t.Errorf("fetch error must be reported, got %+v", fetchErr)
	}

	if got := otelCollectorComponentHealth(service, true, notFound, true, now); got.Component != "" {
		t.Errorf("a missing collector of an existing workload is applied without gating Ready, got %+v", got)
	}
	pending := otelCollectorComponentHealth(service, true, notFound, false, now)
	if pending.State != constants.AIMStatusProgressing ||
		pending.Reason != aimv1alpha1.AIMServiceReasonOpenTelemetryCollectorPending ||
		len(pending.Errors) != 0 {
		t.Errorf("a new workload waiting for its collector must be Progressing without errors, got %+v", pending)
	}

	terminating := func(deletedAgo time.Duration) controllerutils.FetchResult[*metav1.PartialObjectMetadata] {
		obj := newOTelCollectorMetadata()
		obj.Name = "isvc-predictor"
		obj.DeletionTimestamp = ptr.To(metav1.NewTime(now.Add(-deletedAgo)))
		return controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Value: obj}
	}
	if got := otelCollectorComponentHealth(service, true, terminating(30*time.Second), true, now); got.Component != "" {
		t.Errorf("a handover within the timeout is not a problem, got %+v", got)
	}
	stuck := otelCollectorComponentHealth(service, true, terminating(otelCollectorHandoverTimeout), true, now)
	if stuck.Component != ComponentOpenTelemetryCollector ||
		stuck.State != constants.AIMStatusDegraded ||
		stuck.Reason != aimv1alpha1.AIMServiceReasonOpenTelemetryCollectorHandoverStuck {
		t.Errorf("a collector terminating past the timeout must be reported as stuck, got %+v", stuck)
	}
	if len(stuck.Errors) != 0 {
		t.Errorf("a stuck handover must not block apply, got errors %v", stuck.Errors)
	}
	if got := otelCollectorComponentHealth(NewService("svc").Build(), true, terminating(time.Hour), true, now); got.Component != "" {
		t.Errorf("a service that needs no collector must not report a stuck one, got %+v", got)
	}
}

func TestClearRecoveredOTelCollectorCondition(t *testing.T) {
	service := autoscaledService(validVLLMMetric())
	now := time.Now()
	notFound := controllerutils.FetchResult[*metav1.PartialObjectMetadata]{
		Error: apierrors.NewNotFound(schema.GroupResource{Resource: "opentelemetrycollectors"}, "x"),
	}
	present := controllerutils.FetchResult[*metav1.PartialObjectMetadata]{Value: newOTelCollectorMetadata()}

	clearRecoveredOTelCollectorCondition(nil, service, true, true, present, true, now)

	cm := controllerutils.NewConditionManager(nil)
	cm.MarkFalse(otelCollectorConditionType, aimv1alpha1.AIMServiceReasonOpenTelemetryCollectorUnavailable, "missing")
	clearRecoveredOTelCollectorCondition(cm, service, true, false, controllerutils.FetchResult[*metav1.PartialObjectMetadata]{}, true, now)
	if cm.Get(otelCollectorConditionType) == nil {
		t.Fatal("condition must stay while the API is missing")
	}
	clearRecoveredOTelCollectorCondition(cm, service, true, true, present, true, now)
	if cm.Get(otelCollectorConditionType) != nil {
		t.Error("condition must be removed once the problem is resolved")
	}

	cm.MarkFalse(otelCollectorConditionType, controllerutils.ReasonApplyFailed, "quota exceeded")
	clearRecoveredOTelCollectorCondition(cm, service, true, true, notFound, true, now)
	if cm.Get(otelCollectorConditionType) == nil {
		t.Fatal("a failed apply must stay reported while the collector does not exist")
	}
	clearRecoveredOTelCollectorCondition(cm, service, true, true, present, true, now)
	if cm.Get(otelCollectorConditionType) != nil {
		t.Error("a failed apply must be cleared once the collector exists")
	}

	cm.MarkFalse(otelCollectorConditionType, controllerutils.ReasonApplyFailed, "quota exceeded")
	clearRecoveredOTelCollectorCondition(cm, service, false, true, controllerutils.FetchResult[*metav1.PartialObjectMetadata]{}, true, now)
	if cm.Get(otelCollectorConditionType) != nil {
		t.Error("the condition must be removed once AIM Engine no longer manages the collector")
	}
}

func TestSetPodMetricsForwardedCondition(t *testing.T) {
	setPodMetricsForwardedCondition(nil, autoscaledService(podMetric("q")))

	cm := controllerutils.NewConditionManager(nil)
	setPodMetricsForwardedCondition(cm, autoscaledService(podMetric("a", "a"), podMetric("vllm:num_requests_running")))
	cond := cm.Get(aimv1alpha1.AIMServiceConditionPodMetricsForwarded)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != aimv1alpha1.AIMServiceReasonQueryMetricsNotListed {
		t.Fatalf("condition = %+v, want False/%s", cond, aimv1alpha1.AIMServiceReasonQueryMetricsNotListed)
	}
	if !strings.Contains(cond.Message, "spec.autoScaling.metrics[1]") || strings.Contains(cond.Message, "metrics[0]") {
		t.Errorf("message must name only the query-only metric, got %q", cond.Message)
	}

	setPodMetricsForwardedCondition(cm, autoscaledService(podMetric("a", "a")))
	if cm.Get(aimv1alpha1.AIMServiceConditionPodMetricsForwarded) != nil {
		t.Error("condition must be removed once every metric lists metricNames")
	}
}

func TestDetectOpenTelemetryCollectorAPI(t *testing.T) {
	served := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{}}
	served.Resources = []*metav1.APIResourceList{{
		GroupVersion: "opentelemetry.io/v1beta1",
		APIResources: []metav1.APIResource{{Name: "opentelemetrycollectors", Kind: "OpenTelemetryCollector"}},
	}}
	if ok, err := detectOpenTelemetryCollectorAPI(served); err != nil || !ok {
		t.Errorf("served API: got (%v, %v)", ok, err)
	}

	otherVersion := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{}}
	otherVersion.Resources = []*metav1.APIResourceList{{
		GroupVersion: "opentelemetry.io/v1alpha1",
		APIResources: []metav1.APIResource{{Name: "opentelemetrycollectors", Kind: "OpenTelemetryCollector"}},
	}}
	if ok, err := detectOpenTelemetryCollectorAPI(otherVersion); err != nil || ok {
		t.Errorf("only v1alpha1 served: got (%v, %v)", ok, err)
	}

	otherKind := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{}}
	otherKind.Resources = []*metav1.APIResourceList{{
		GroupVersion: "opentelemetry.io/v1beta1",
		APIResources: []metav1.APIResource{{Name: "targetallocators", Kind: "TargetAllocator"}},
	}}
	if ok, err := detectOpenTelemetryCollectorAPI(otherKind); err != nil || ok {
		t.Errorf("group version without collectors: got (%v, %v)", ok, err)
	}

	failing := &fakediscovery.FakeDiscovery{Fake: &clienttesting.Fake{}}
	failing.PrependReactor("get", "resource", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection refused")
	})
	if _, err := detectOpenTelemetryCollectorAPI(failing); err == nil {
		t.Error("a discovery failure must be returned, not read as a missing API")
	}
}
