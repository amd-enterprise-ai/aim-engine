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

package aimmodel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	controllerutils "github.com/amd-enterprise-ai/aim-engine/internal/controller/utils"
	discoverylock "github.com/amd-enterprise-ai/aim-engine/internal/discovery/lock"
	"github.com/amd-enterprise-ai/aim-engine/internal/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimprofile"
)

// DiscoveryFetch is the raw state the reconciler pulls from the cluster for the
// discovery subsystem of an AIMModel/AIMClusterModel.
type DiscoveryFetch struct {
	Cache controllerutils.FetchResult[*corev1.ConfigMap]
	Job   controllerutils.FetchResult[*batchv1.Job]
	// PullError is the image pull error of a running Job's pod, if any.
	PullError controllerutils.FetchResult[*utils.ImagePullError]
}

// DiscoveryDecision is the composed output of the discovery state machine. Exactly
// one of {Catalog, DesiredJob} is set when we are making forward progress; both
// may be nil if we are waiting on an in-flight Job.
type DiscoveryDecision struct {
	// Catalog is the normalized catalog parsed out of a valid cache ConfigMap.
	// If nil, the caller must not attempt to build profiles yet.
	Catalog *aimprofile.DiscoveryCatalog

	// DesiredCache is a ConfigMap to apply (produced by scraping a successful Job).
	// Nil when the existing cache is already valid.
	DesiredCache *corev1.ConfigMap

	// DesiredJob is a Job to apply when we need a (new) discovery run and the
	// global concurrency cap permits it.
	DesiredJob *batchv1.Job

	// CompletedJobToDelete is a finished Job that can be garbage-collected once
	// its logs have been consumed into a cache.
	CompletedJobToDelete *batchv1.Job

	// RequeueAfter is non-zero when we explicitly want the controller to come
	// back (cap exhausted, awaiting Job progress, backoff).
	RequeueAfter time.Duration

	// State is the new status to stamp on the object, capturing attempts/backoff.
	State *aimv1alpha1.ModelDiscoveryState

	// Reason / Message describe the current discovery phase for status decoration.
	Reason  string
	Message string

	// BuildErr, if non-nil, should short-circuit profile generation: discovery
	// is broken for a reason the operator cannot retry through.
	BuildErr error

	// Progressing reports whether we should treat this as an in-flight async
	// process (awaiting discovery, awaiting job, backing off).
	Progressing bool
}

// DiscoveryInputs is everything callers must supply to resolve the discovery
// state for a single AIMModel or AIMClusterModel reconcile pass.
type DiscoveryInputs struct {
	Kind             string // DiscoveryKindAIMModel or DiscoveryKindAIMClusterModel
	ModelName        string
	ModelUID         string
	Namespace        string // cache/job namespace; for cluster models this is operator ns
	Image            string
	ImagePullSecrets []corev1.LocalObjectReference
	ServiceAccount   string
	Tolerations      []corev1.Toleration
	OwnerRef         metav1.OwnerReference
	CurrentState     *aimv1alpha1.ModelDiscoveryState
	Clientset        kubernetes.Interface

	// BlockedByImageMetadata holds off new discovery Jobs while a missing image
	// or pull secret, or an invalid reference, blocks the model.
	BlockedByImageMetadata bool
}

// FetchDiscoveryState pulls the latest cache + Job for the model. It never returns
// an error; individual errors are captured in the FetchResult wrappers so that
// ComposeState can still make progress on the parts it has.
func FetchDiscoveryState(ctx context.Context, c client.Client, in DiscoveryInputs) DiscoveryFetch {
	cacheName, err := discoveryCacheName(in.ModelName)
	if err != nil {
		return DiscoveryFetch{Cache: controllerutils.FetchResult[*corev1.ConfigMap]{Error: err}}
	}
	cache := controllerutils.Fetch(ctx, c, client.ObjectKey{Name: cacheName, Namespace: in.Namespace}, &corev1.ConfigMap{})
	job := FetchDiscoveryJob(ctx, c, in.Kind, in.Namespace, in.ModelName)
	fetch := DiscoveryFetch{Cache: cache, Job: job}
	if job.Value != nil && !IsDiscoveryJobComplete(job.Value) {
		pullErr, err := utils.CheckJobPodImagePullStatus(ctx, c, job.Value, job.Value.Namespace)
		fetch.PullError = controllerutils.FetchResult[*utils.ImagePullError]{Value: pullErr, Error: err}
	}
	return fetch
}

// DecideDiscovery evaluates the current cache / Job / state tuple and returns
// what the reconcile pipeline should do next: load a catalog, apply a new cache,
// create a Job, wait for backoff, or surface an error.
func DecideDiscovery(ctx context.Context, c client.Client, in DiscoveryInputs, fetch DiscoveryFetch) DiscoveryDecision {
	logger := log.FromContext(ctx).WithName("aimmodel-discovery")

	specHash := ComputeDiscoverySpecHash(in.Image, in.ImagePullSecrets, in.ServiceAccount, DiscoveryCommandVersion)
	nextState := cloneOrNewDiscoveryState(in.CurrentState)
	nextState.SpecHash = specHash

	cache := fetch.Cache.Value
	// If the cache exists and matches the current spec hash, load the catalog
	// straight from it — no Job required.
	if cache != nil && CacheOwnedByModel(cache, in.ModelUID) && CacheHasMatchingSpecHash(cache, specHash) &&
		(aimprofile.HasRawProfileKeys(cache) || cache.Data[aimprofile.DiscoveryCacheMetadataKey] != "") {
		catalog, err := aimprofile.CachedDiscoveryCatalog(cache)
		if err == nil && catalog.SourceImage != in.Image {
			err = fmt.Errorf("catalog source image does not match current discovery inputs")
		}
		if err != nil {
			logger.Error(err, "discovery cache is malformed, falling back to re-discovery", "cache", client.ObjectKeyFromObject(cache))
		} else {
			return DiscoveryDecision{
				Catalog: catalog,
				State:   nextState,
				Reason:  "DiscoveryCacheValid",
				Message: "Using cached discovery result",
			}
		}
	}

	job := fetch.Job.Value
	if job != nil {
		owner := metav1.GetControllerOf(job)
		if owner == nil || owner.Name != in.ModelName || owner.Kind != in.OwnerRef.Kind {
			return DiscoveryDecision{
				State: nextState, Reason: "DiscoveryJobOwnershipMismatch",
				BuildErr: fmt.Errorf("discovery job %s is not owned by model %s", job.Name, in.ModelName),
			}
		}
		if string(owner.UID) != in.ModelUID || job.Name != discoveryJobName(in.Kind, in.ModelName, specHash) {
			return DiscoveryDecision{
				State: nextState, CompletedJobToDelete: job, Progressing: true,
				RequeueAfter: 5 * time.Second, Reason: "DiscoveryInputsChanged",
				Message: "Replacing discovery job for previous model ownership or discovery inputs",
			}
		}
		if !IsDiscoveryJobComplete(job) {
			// A pod that can't pull its image never fails on its own. Deleting
			// the Job frees its slot under the global cap without waiting for
			// the Job deadline. Auth and not-found errors don't clear by
			// themselves; other pull errors get discoveryPullRetryGrace.
			pullErr := fetch.PullError.Value
			pullFailed := pullErr != nil && (pullErr.Type == utils.ImagePullErrorAuth ||
				pullErr.Type == utils.ImagePullErrorNotFound ||
				(job.Status.StartTime != nil && time.Since(job.Status.StartTime.Time) >= discoveryPullRetryGrace))
			if pullFailed {
				failure := fmt.Sprintf("cannot pull image %s (%s)", in.Image, pullErr.Reason)
				if pullErr.Message != "" {
					failure += ": " + pullErr.Message
				}
				recordDiscoveryFailure(nextState, job, failure)
				return DiscoveryDecision{
					State:                nextState,
					CompletedJobToDelete: job,
					Progressing:          true,
					RequeueAfter:         5 * time.Second,
					Reason:               "DiscoveryImagePullFailed",
					Message:              fmt.Sprintf("Deleting discovery Job %s: %s", job.Name, failure),
				}
			}
			// Job is still running; just wait.
			return DiscoveryDecision{
				State:        nextState,
				Progressing:  true,
				RequeueAfter: 5 * time.Second,
				Reason:       "DiscoveryInProgress",
				Message:      fmt.Sprintf("Discovery Job %s is still running", job.Name),
			}
		}

		if IsDiscoveryJobSucceeded(job) {
			// Pod logs should be available. Parse them and produce a cache.
			cm, parseErr := buildCacheFromJob(ctx, c, in, job, specHash)
			if parseErr != nil {
				recordDiscoveryFailure(nextState, job, "LogParseFailed")
				logger.Error(parseErr, "failed to parse discovery logs", "job", job.Name)
				return DiscoveryDecision{
					State:                nextState,
					Progressing:          true,
					CompletedJobToDelete: job,
					Reason:               "LogParseFailed",
					Message:              parseErr.Error(),
				}
			}
			// Attach owner so the cache is GC'd with the model.
			cm.OwnerReferences = []metav1.OwnerReference{in.OwnerRef}
			decision := decideDiscoveredCache(nextState, job, cm)
			if decision.Catalog == nil {
				logger.Error(errors.New(decision.Message), "failed to parse discovered profiles", "job", job.Name)
			}
			return decision
		}

		// Job failed: record the reason, bump attempts, let backoff gate the retry.
		reason := GetDiscoveryJobFailureReason(job)
		recordDiscoveryFailure(nextState, job, reason)
		return DiscoveryDecision{
			State:                nextState,
			CompletedJobToDelete: job,
			Progressing:          true,
			RequeueAfter:         5 * time.Second,
			Reason:               "DiscoveryFailed",
			Message:              fmt.Sprintf("Discovery Job %s failed: %s", job.Name, reason),
		}
	}

	// The model's blocked apply would drop a new Job, so no attempt is counted.
	// The requeue re-reads the image: neither the registry nor pull secrets are
	// watched, and the inspector caches a 404 for no longer than this requeue.
	if in.BlockedByImageMetadata {
		return DiscoveryDecision{
			State:        nextState,
			Progressing:  true,
			RequeueAfter: time.Duration(constants.DiscoveryBaseBackoffSeconds) * time.Second,
			Reason:       "AwaitingImageMetadata",
			Message:      "Waiting for ImageMetadataReady before starting a discovery Job",
		}
	}

	// No valid cache and no Job: decide whether to create one now (respecting backoff + cap).
	shouldCreate, retryIn, backoffReason, backoffMsg := ShouldCreateDiscoveryJob(in.CurrentState, specHash, time.Now())
	if !shouldCreate {
		return DiscoveryDecision{
			State:        nextState,
			Progressing:  true,
			RequeueAfter: retryIn,
			Reason:       backoffReason,
			Message:      backoffMsg,
		}
	}

	active, err := discoverylock.CountActiveDiscoveryJobs(ctx, c)
	if err != nil {
		return DiscoveryDecision{
			State:        nextState,
			Progressing:  true,
			RequeueAfter: 5 * time.Second,
			Reason:       "DiscoveryCountFailed",
			Message:      err.Error(),
		}
	}
	if active >= constants.MaxConcurrentDiscoveryJobs {
		return DiscoveryDecision{
			State:        nextState,
			Progressing:  true,
			RequeueAfter: 5 * time.Second,
			Reason:       "DiscoveryCapReached",
			Message:      fmt.Sprintf("Waiting for discovery slot (%d/%d active)", active, constants.MaxConcurrentDiscoveryJobs),
		}
	}

	// Schedule a new Job.
	nextState.Attempts++
	nextState.LastAttemptTime = nowPtr()
	newJob := BuildDiscoveryJob(DiscoveryJobSpec{
		ModelName:        in.ModelName,
		ModelUID:         in.ModelUID,
		Namespace:        in.Namespace,
		Image:            in.Image,
		ImagePullSecrets: in.ImagePullSecrets,
		ServiceAccount:   in.ServiceAccount,
		Tolerations:      in.Tolerations,
		SpecHash:         specHash,
		OwnerRef:         in.OwnerRef,
		Kind:             in.Kind,
	})
	return DiscoveryDecision{
		DesiredJob:  newJob,
		State:       nextState,
		Progressing: true,
		Reason:      "DiscoveryStarted",
		Message:     fmt.Sprintf("Started discovery Job %s", newJob.Name),
	}
}

func buildCacheFromJob(ctx context.Context, c client.Client, in DiscoveryInputs, job *batchv1.Job, specHash string) (*corev1.ConfigMap, error) {
	raw, err := ReadDiscoveryPodLogs(ctx, c, in.Clientset, job)
	if err != nil {
		return nil, fmt.Errorf("read discovery logs: %w", err)
	}
	parsed, err := ParseDiscoveryLogs(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("parse discovery logs: %w", err)
	}
	// Surface non-fatal per-record parse warnings (e.g. malformed base64
	// payloads) so operators have a breadcrumb when a profile is missing
	// from the catalog. The discovery succeeds overall — the dropped
	// records are intentionally non-fatal — but silent drops were a
	// recurring "where did my profile go?" diagnostic gap.
	if len(parsed.Warnings) > 0 {
		logger := log.FromContext(ctx).WithName("aimmodel-discovery")
		for _, w := range parsed.Warnings {
			logger.Info("discovery log parse warning", "model", in.ModelName, "warning", w)
		}
	}

	cacheName, err := discoveryCacheName(in.ModelName)
	if err != nil {
		return nil, err
	}

	cm, err := BuildDiscoveryCacheConfigMap(DiscoveryCacheInput{
		Name:                    cacheName,
		Namespace:               in.Namespace,
		ModelUID:                in.ModelUID,
		ModelName:               in.ModelName,
		Profiles:                parsed.Profiles,
		OrderedPaths:            parsed.OrderedPaths,
		SourceImage:             in.Image,
		AimID:                   parsed.Env["AIM_ID"],
		BaseImage:               parsed.Env["AIM_BASE_IMAGE_REF"],
		SourceSpecHash:          specHash,
		DiscoveryCommandVersion: DiscoveryCommandVersion,
	})
	if err != nil {
		return nil, err
	}
	return cm, nil
}

// decideDiscoveredCache parses the cache built from the logs of a succeeded
// Job. A cache that parses ends the attempts. One that doesn't is not stored
// and counts as a failed attempt: the image would produce the same profiles
// again, so the backoff must gate the next Job. The recorded failure carries
// the parse error, so the backoff message still names the profile file.
func decideDiscoveredCache(state *aimv1alpha1.ModelDiscoveryState, job *batchv1.Job, cm *corev1.ConfigMap) DiscoveryDecision {
	catalog, err := aimprofile.CachedDiscoveryCatalog(cm)
	if err != nil {
		recordDiscoveryFailure(state, job, "CacheParseFailed: "+err.Error())
		return DiscoveryDecision{
			State:                state,
			CompletedJobToDelete: job,
			Progressing:          true,
			Reason:               "CacheParseFailed",
			Message:              err.Error(),
		}
	}
	state.Attempts = 0
	state.LastFailureReason = ""
	state.LastAttemptTime = nil
	return DiscoveryDecision{
		Catalog:              catalog,
		DesiredCache:         cm,
		CompletedJobToDelete: job,
		State:                state,
		Reason:               "DiscoverySucceeded",
		Message:              fmt.Sprintf("Discovered %d profiles", len(catalog.Profiles)),
	}
}

// recordDiscoveryFailure counts the failure of job toward the backoff once.
// The status write re-enqueues the model, and a reconcile that still sees the
// deleted Job must not count it again: counting moves LastAttemptTime past the
// Job's creation. Both times are stored in whole seconds, so a Job created in
// the same second as the attempt that started it still counts.
func recordDiscoveryFailure(state *aimv1alpha1.ModelDiscoveryState, job *batchv1.Job, reason string) {
	if state.LastAttemptTime == nil || !state.LastAttemptTime.After(job.CreationTimestamp.Time) {
		state.Attempts++
		state.LastAttemptTime = nowPtr()
	}
	state.LastFailureReason = reason
}

func cloneOrNewDiscoveryState(in *aimv1alpha1.ModelDiscoveryState) *aimv1alpha1.ModelDiscoveryState {
	if in == nil {
		return &aimv1alpha1.ModelDiscoveryState{}
	}
	return in.DeepCopy()
}

func nowPtr() *metav1.Time {
	now := metav1.NewTime(time.Now())
	return &now
}
