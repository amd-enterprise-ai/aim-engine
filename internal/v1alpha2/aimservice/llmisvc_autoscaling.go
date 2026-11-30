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

	"github.com/go-logr/logr"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"knative.dev/pkg/kmeta"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	v1alpha1svc "github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimservice"
)

// An autoscaled LLMInferenceService is scaled by AIM Engine, not KServe: the
// LLMInferenceService leaves spec.replicas unset (KServe then preserves the
// Deployment's replica count), the shared KEDA ScaledObject targets the
// <name>-kserve Deployment, and AIM Engine creates the per-service
// OpenTelemetry collector sidecar (v1alpha1svc.PlanOTelCollector) that KServe
// creates for an autoscaled InferenceService.

const llmAutoscalingComponent = "LLMInferenceServiceAutoscaling"

// llmDeploymentName is the Deployment KServe runs an LLMInferenceService's
// main workload in.
func llmDeploymentName(llmServiceName string) string {
	return kmeta.ChildName(llmServiceName, "-kserve")
}

// planAutoscaling returns the KEDA ScaledObject for the serving workload: the
// InferenceService predictor or the LLMInferenceService Deployment. Empty when
// the service does not autoscale.
func planAutoscaling(
	ctx context.Context,
	service *aimv1alpha2.AIMService,
	obs ServiceObservation,
	effectiveResources *corev1.ResourceRequirements,
) []client.Object {
	if !obs.servesLLM {
		if so := v1alpha1svc.PlanScaledObject(ctx, service, effectiveResources, obs.mergedRuntimeConfig.Value); so != nil {
			return []client.Object{so}
		}
		return nil
	}
	if !v1alpha1svc.HasAutoscaling(service) || obs.isvcName == "" {
		return nil
	}
	if so := v1alpha1svc.PlanScaledObjectForDeployment(
		ctx, service, effectiveResources, obs.mergedRuntimeConfig.Value,
		llmDeploymentName(obs.isvcName), llmWorkloadServiceName(obs.isvcName),
	); so != nil {
		return []client.Object{so}
	}
	return nil
}

// planOTelCollector plans the metrics collector sidecar config of the serving
// workload when AIM Engine manages it, and reports whether a workload that
// does not exist yet must wait for it: the OpenTelemetry Operator injects the
// sidecar only into pods admitted while the collector exists.
func planOTelCollector(
	planResult *controllerutils.PlanResult,
	service *aimv1alpha2.AIMService,
	obs ServiceObservation,
	workloadExists bool,
) (wait bool) {
	if !obs.managesOTelCollector || !obs.otelCollectorServed {
		return false
	}
	v1alpha1svc.PlanOTelCollector(planResult, service, obs.otelCollectorName, obs.inferenceService, obs.otelCollector)
	return !workloadExists && v1alpha1svc.OTelCollectorPending(service, obs.otelCollector)
}

// fetchStaleAutoscaling reads the KEDA ScaledObject AIM Engine creates for an
// autoscaled service once the service no longer autoscales. The kind is not
// watched or cached, so it is read by name, and only while the
// HorizontalPodAutoscaler KEDA keeps for the ScaledObject exists. Services
// that never autoscaled, and clusters without KEDA, cost no reads. The HPA is
// watched, so one KEDA creates late still triggers the cleanup. The collector
// is watched, and v1alpha1svc.PlanOTelCollector removes it.
func fetchStaleAutoscaling(
	ctx context.Context,
	reader client.Reader,
	service *aimv1alpha2.AIMService,
	kedaHPA controllerutils.FetchResult[*autoscalingv2.HorizontalPodAutoscaler],
	servesLLM bool,
) []controllerutils.FetchResult[*unstructured.Unstructured] {
	if v1alpha1svc.HasAutoscaling(service) || !kedaHPA.OK() || kedaHPA.Value == nil {
		return nil
	}
	isvcName, err := v1alpha1svc.GenerateInferenceServiceName(service.Name, service.Namespace)
	if err != nil {
		return nil
	}
	name := isvcName + constants.PredictorServiceSuffix
	if servesLLM {
		name = llmDeploymentName(isvcName)
	}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(v1alpha1svc.ScaledObjectGVK)
	result := controllerutils.FetchDirect(ctx, reader, client.ObjectKey{Namespace: service.Namespace, Name: name}, obj)
	if result.IsNotFound() || meta.IsNoMatchError(result.Error) {
		return nil
	}
	return []controllerutils.FetchResult[*unstructured.Unstructured]{result}
}

// planStaleAutoscalingCleanup deletes the ScaledObject the service controls
// once it no longer autoscales. A ScaledObject left behind would keep scaling
// the workload.
func planStaleAutoscalingCleanup(plan *controllerutils.PlanResult, obs ServiceObservation, logger logr.Logger) {
	for _, fetched := range obs.staleAutoscaling {
		if fetched.HasError() {
			logger.V(1).Info("Cannot read an autoscaling object to clean up", "err", fetched.Error.Error())
			continue
		}
		if obj := fetched.Value; obj != nil && metav1.IsControlledBy(obj, obs.service) {
			logger.Info("Deleting the autoscaling object of a service that no longer autoscales",
				"kind", obj.GetKind(), "name", obj.GetName())
			plan.Delete(obj)
		}
	}
}

// llmAutoscalingApplies reports whether the service is autoscaled and served by
// an LLMInferenceService.
func llmAutoscalingApplies(service *aimv1alpha2.AIMService, fetch ServiceFetchResult) bool {
	return fetch.servesLLM && v1alpha1svc.HasAutoscaling(service)
}

// llmAutoscalingComponentHealth rejects an autoscaled LLMInferenceService-served
// service when the cluster does not serve the OpenTelemetryCollector kind.
// Without the collector sidecar the ScaledObject's user metric triggers never
// receive data, so the planner skips the collector and the service reports
// ConfigValid=False until the OpenTelemetry Operator is installed and AIM
// Engine restarted.
func llmAutoscalingComponentHealth(service *aimv1alpha2.AIMService, fetch ServiceFetchResult) controllerutils.ComponentHealth {
	if !llmAutoscalingApplies(service, fetch) {
		return controllerutils.ComponentHealth{}
	}
	if fetch.otelCollectorServed {
		return controllerutils.ComponentHealth{
			Component:      llmAutoscalingComponent,
			State:          constants.AIMStatusReady,
			Reason:         aimv1alpha1.AIMServiceReasonOpenTelemetryCollectorAvailable,
			Message:        "The cluster serves the OpenTelemetryCollector kind the metric collector sidecar needs",
			DependencyType: controllerutils.DependencyTypeUpstream,
		}
	}
	reason := aimv1alpha1.AIMServiceReasonOpenTelemetryCollectorUnavailable
	message := "Autoscaling an LLMInferenceService-served AIMService requires the OpenTelemetry Operator " +
		"(opentelemetry.io/v1beta1 OpenTelemetryCollector); install it and restart AIM Engine"
	return controllerutils.ComponentHealth{
		Component:      llmAutoscalingComponent,
		State:          constants.AIMStatusFailed,
		Reason:         reason,
		Message:        message,
		DependencyType: controllerutils.DependencyTypeUpstream,
		Errors:         []error{controllerutils.NewInvalidSpecError(reason, message, nil)},
	}
}

// workloadExists reports whether the serving workload, the LLMInferenceService
// or the InferenceService, has been observed.
func (fetch ServiceFetchResult) workloadExists() bool {
	if fetch.servesLLM {
		return fetch.llmInferenceService.OK() && fetch.llmInferenceService.Value != nil
	}
	return fetch.inferenceService.OK() && fetch.inferenceService.Value != nil
}

// workloadPodCount is the number of observed serving pods: LLMInferenceService
// workload pods or InferenceService predictor pods.
func (obs ServiceObservation) workloadPodCount() int {
	if obs.servesLLM {
		return podItemCount(obs.llmInferenceServicePods)
	}
	return podItemCount(obs.inferenceServicePods)
}

// workloadReady reports whether the serving workload reports Ready.
func (obs ServiceObservation) workloadReady() bool {
	if obs.servesLLM {
		return llmInferenceServiceReady(obs.llmInferenceService)
	}
	return v1alpha1svc.InferenceServiceReady(obs.inferenceService)
}
