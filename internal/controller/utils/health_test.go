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

package controllerutils

import (
	"errors"
	"testing"

	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
)

func TestDeriveStateFromErrors(t *testing.T) {
	tests := []struct {
		name     string
		errs     []error
		expected constants.AIMStatus
	}{
		{
			name:     "No errors returns Ready",
			errs:     []error{},
			expected: constants.AIMStatusReady,
		},
		{
			name:     "Nil errors returns Ready",
			errs:     nil,
			expected: constants.AIMStatusReady,
		},
		{
			name: "InvalidSpec error returns Failed",
			errs: []error{
				NewInvalidSpecError("InvalidConfig", "Invalid configuration", nil),
			},
			expected: constants.AIMStatusFailed,
		},
		{
			name: "Auth error returns Failed",
			errs: []error{
				NewAuthError("Forbidden", "Insufficient permissions", nil),
			},
			expected: constants.AIMStatusFailed,
		},
		{
			name: "ResourceExhaustion error returns Failed",
			errs: []error{
				NewResourceExhaustionError("StorageFull", "No space left on device", nil),
			},
			expected: constants.AIMStatusFailed,
		},
		{
			name: "MissingUpstreamDependency error returns Degraded",
			errs: []error{
				NewMissingUpstreamDependencyError("ImageNotFound", "Image not found", nil),
			},
			expected: constants.AIMStatusDegraded,
		},
		{
			name: "Infrastructure error returns Degraded",
			errs: []error{
				NewInfrastructureError("NetworkTimeout", "Network timeout", nil),
			},
			expected: constants.AIMStatusDegraded,
		},
		{
			name: "MissingDependency error returns Progressing",
			errs: []error{
				NewMissingDownstreamDependencyError("NotFound", "Model not found", nil),
			},
			expected: constants.AIMStatusProgressing,
		},
		{
			name: "Multiple errors - worst status wins (Failed > Degraded > Progressing)",
			errs: []error{
				NewInfrastructureError("Timeout", "Timeout", nil),
				NewInvalidSpecError("Invalid", "Invalid", nil),
			},
			expected: constants.AIMStatusFailed,
		},
		{
			name: "Multiple errors - auth and missing dep returns Failed",
			errs: []error{
				NewMissingDownstreamDependencyError("NotFound", "Not found", nil),
				NewAuthError("Forbidden", "Forbidden", nil),
			},
			expected: constants.AIMStatusFailed,
		},
		{
			name: "Multiple errors - worst status wins (Degraded > Progressing)",
			errs: []error{
				NewMissingDownstreamDependencyError("NotFound", "Not found", nil),
				NewInfrastructureError("Timeout", "Timeout", nil),
			},
			expected: constants.AIMStatusDegraded,
		},
		{
			name: "Unknown error category returns Progressing",
			errs: []error{
				errors.New("some random error"),
			},
			expected: constants.AIMStatusProgressing,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := DeriveStateFromErrors(tt.errs)
			if got != tt.expected {
				t.Errorf("DeriveStateFromErrors() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestComponentHealth_GetState(t *testing.T) {
	ready := constants.AIMStatusReady

	tests := []struct {
		name     string
		ch       ComponentHealth
		expected constants.AIMStatus
	}{
		{
			name: "Explicit state is returned",
			ch: ComponentHealth{
				Component: "Model",
				State:     ready,
			},
			expected: constants.AIMStatusReady,
		},
		{
			name: "Empty state with no errors derives Ready",
			ch: ComponentHealth{
				Component: "Model",
				Errors:    []error{},
			},
			expected: constants.AIMStatusReady,
		},
		{
			name: "Empty state with InvalidSpec error derives Failed",
			ch: ComponentHealth{
				Component: "Model",
				Errors: []error{
					NewInvalidSpecError("Invalid", "Invalid", nil),
				},
			},
			expected: constants.AIMStatusFailed,
		},
		{
			name: "Explicit state overrides errors",
			ch: ComponentHealth{
				Component: "Model",
				State:     ready,
				Errors: []error{
					NewInvalidSpecError("Invalid", "Invalid", nil),
				},
			},
			expected: constants.AIMStatusReady,
		},
		{
			name: "Empty state with Infrastructure error derives Degraded",
			ch: ComponentHealth{
				Component: "Model",
				Errors: []error{
					NewInfrastructureError("Timeout", "Timeout", nil),
				},
			},
			expected: constants.AIMStatusDegraded,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.ch.GetState()
			if got != tt.expected {
				t.Errorf("GetState() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestComponentHealth_GetReason(t *testing.T) {
	tests := []struct {
		name     string
		ch       ComponentHealth
		expected string
	}{
		{
			name: "Explicit reason is returned",
			ch: ComponentHealth{
				Component: "Model",
				Reason:    "CustomReason",
			},
			expected: "CustomReason",
		},
		{
			name: "Empty reason with no errors returns Ready",
			ch: ComponentHealth{
				Component: "Model",
				Reason:    "",
				Errors:    []error{},
			},
			expected: "Ready",
		},
		{
			name: "Empty reason with error derives from categorized error",
			ch: ComponentHealth{
				Component: "Model",
				Reason:    "",
				Errors: []error{
					NewInvalidSpecError("InvalidConfig", "Configuration is invalid", nil),
				},
			},
			expected: "InvalidConfig",
		},
		{
			name: "Explicit reason overrides errors",
			ch: ComponentHealth{
				Component: "Model",
				Reason:    "CustomReason",
				Errors: []error{
					NewInvalidSpecError("InvalidConfig", "Configuration is invalid", nil),
				},
			},
			expected: "CustomReason",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.ch.GetReason()
			if got != tt.expected {
				t.Errorf("GetReason() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestComponentHealth_GetMessage(t *testing.T) {
	tests := []struct {
		name     string
		ch       ComponentHealth
		expected string
	}{
		{
			name: "Explicit message is returned",
			ch: ComponentHealth{
				Component: "Model",
				Message:   "Custom message",
			},
			expected: "Custom message",
		},
		{
			name: "Empty message with no errors returns empty",
			ch: ComponentHealth{
				Component: "Model",
				Message:   "",
				Errors:    []error{},
			},
			expected: "",
		},
		{
			name: "Empty message with error derives from categorized error",
			ch: ComponentHealth{
				Component: "Model",
				Message:   "",
				Errors: []error{
					NewInvalidSpecError("InvalidConfig", "Configuration is invalid", nil),
				},
			},
			expected: "Configuration is invalid",
		},
		{
			name: "Explicit message overrides errors",
			ch: ComponentHealth{
				Component: "Model",
				Message:   "Custom message",
				Errors: []error{
					NewInvalidSpecError("InvalidConfig", "Configuration is invalid", nil),
				},
			},
			expected: "Custom message",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.ch.GetMessage()
			if got != tt.expected {
				t.Errorf("GetMessage() = %v, want %v", got, tt.expected)
			}
		})
	}
}

func TestComponentHealth_FullyDerived(t *testing.T) {
	// Test case: ComponentHealth with only errors (no explicit state/reason/message)
	ch := ComponentHealth{
		Component: "ImageRegistry",
		Errors: []error{
			NewInvalidSpecError("InvalidCredentials", "Image pull secret is invalid", nil),
		},
	}

	// All fields should be derived from the error
	if got := ch.GetState(); got != constants.AIMStatusFailed {
		t.Errorf("GetState() = %v, want %v", got, constants.AIMStatusFailed)
	}

	if got := ch.GetReason(); got != "InvalidCredentials" {
		t.Errorf("GetReason() = %v, want InvalidCredentials", got)
	}

	if got := ch.GetMessage(); got != "Image pull secret is invalid" {
		t.Errorf("GetMessage() = %v, want 'Image pull secret is invalid'", got)
	}
}

func TestComponentHealth_ExplicitOverrides(t *testing.T) {
	// Test case: Explicit state/reason/message overrides error-derived values
	progressing := constants.AIMStatusProgressing
	ch := ComponentHealth{
		Component: "Model",
		State:     progressing,
		Reason:    "NotReady",
		Message:   "Waiting for model to become ready",
		Errors: []error{
			NewMissingDownstreamDependencyError("NotReady", "Model not ready", nil),
		},
	}

	if got := ch.GetState(); got != constants.AIMStatusProgressing {
		t.Errorf("GetState() = %v, want %v", got, constants.AIMStatusProgressing)
	}

	if got := ch.GetReason(); got != "NotReady" {
		t.Errorf("GetReason() = %v, want NotReady", got)
	}

	if got := ch.GetMessage(); got != "Waiting for model to become ready" {
		t.Errorf("GetMessage() = %v, want 'Waiting for model to become ready'", got)
	}
}

func TestComponentHealth_ChildRef(t *testing.T) {
	// Test that ChildRef can be used for fine-grained tracking
	ch := ComponentHealth{
		Component: "Workload",
		ChildRef: &ChildRef{
			Kind:      "Pod",
			Namespace: "default",
			Name:      "foo-123",
		},
		Errors: []error{
			NewInvalidSpecError("ImagePullBackOff", "Failed to pull container image", nil),
		},
	}

	if ch.ChildRef == nil {
		t.Fatal("ChildRef should not be nil")
	}

	if ch.ChildRef.Kind != "Pod" {
		t.Errorf("ChildRef.Kind = %v, want Pod", ch.ChildRef.Kind)
	}

	if ch.ChildRef.Name != "foo-123" {
		t.Errorf("ChildRef.Name = %v, want foo-123", ch.ChildRef.Name)
	}
}

func TestCategorizeErrorFromLogs(t *testing.T) {
	tests := []struct {
		name     string
		logs     string
		expected errorCategory
		// Matched line returned for the condition message; checked when set.
		line string
	}{
		{
			name: "HF gated repo without token -> auth",
			// Current HF CLI phrasing for a gated repo accessed without an
			// approved token. Regression guard for failure-auth-hf.
			logs:     "Fetching 10 files: 0%\nError: Access denied. This repository requires approval.\n",
			expected: errorCategoryAuth,
		},
		{
			name: "HF gated repo without token (huggingface_hub 2.x) -> auth",
			logs: "Fetching 13 files: 0%\nError: Access denied. " +
				"Model 'meta-llama/Llama-3.2-1B-Instruct' requires approval.\n",
			expected: errorCategoryAuth,
			line:     "Error: Access denied. Model 'meta-llama/Llama-3.2-1B-Instruct' requires approval.",
		},
		{
			name:     "HF nonexistent repo (huggingface_hub 2.x) -> resource not found",
			logs:     "Error: Model 'does-not-exist/nope' not found.\n",
			expected: errorCategoryResourceNotFound,
			line:     "Error: Model 'does-not-exist/nope' not found.",
		},
		{
			name:     "HF restricted model -> auth",
			logs:     "Access to model meta-llama/Llama-3.2-1B is restricted. You must be authenticated.",
			expected: errorCategoryAuth,
		},
		{
			name:     "HF nonexistent repo -> resource not found (precedence over auth)",
			logs:     "Repository Not Found for url: https://huggingface.co/api/models/foo/bar",
			expected: errorCategoryResourceNotFound,
		},
		{
			name:     "S3 access denied -> auth",
			logs:     "An error occurred (AccessDenied) when calling s3 GetObject: access denied",
			expected: errorCategoryAuth,
		},
		{
			// Verbatim from a check-size pod reading a private bucket with
			// credentials that are not allowed to list it. Nothing says "s3"
			// after "denied" and there is no literal 403, so this only
			// classifies via the AccessDenied error code.
			name:     "botocore 403 on listing -> auth",
			logs:     "2026-07-27 09:01:23 ERROR s3_downloader: S3 operation failed: An error occurred (AccessDenied) when calling the ListObjects operation: Access Denied.",
			expected: errorCategoryAuth,
		},
		{
			name:     "botocore NoCredentialsError -> auth",
			logs:     "botocore.exceptions.NoCredentialsError: Unable to locate credentials",
			expected: errorCategoryAuth,
		},
		{
			name:     "s3_downloader exhausted credential chain -> auth",
			logs:     "ERROR s3_downloader: S3 operation failed: Unable to locate credentials: no AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY were set and boto3 found no other credential source",
			expected: errorCategoryAuth,
		},
		{
			// The resource-not-found patterns run before the auth ones, which is
			// what keeps the broad AccessDenied pattern from swallowing a
			// missing bucket. Backends report both facts in the same failure.
			name:     "missing bucket reported alongside a 403 -> resource not found",
			logs:     "An error occurred (NoSuchBucket) when calling ListObjects\nAccessDenied",
			expected: errorCategoryResourceNotFound,
		},
		{
			name:     "empty listing -> resource not found",
			logs:     "ERROR s3_downloader: No objects found at s3://models/nope (after applying download filter)",
			expected: errorCategoryResourceNotFound,
		},
		{
			name:     "no space left -> storage full",
			logs:     "OSError: [Errno 28] No space left on device",
			expected: errorCategoryStorageFull,
		},
		{
			name:     "clean logs -> unknown",
			logs:     "Fetching 10 files: 100%\nDownload complete",
			expected: errorCategoryUnknown,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, line := categorizeErrorFromLogs(tt.logs)
			if got != tt.expected {
				t.Errorf("categorizeErrorFromLogs() category = %v, want %v", got, tt.expected)
			}
			if tt.line != "" && line != tt.line {
				t.Errorf("categorizeErrorFromLogs() line = %q, want %q", line, tt.line)
			}
		})
	}
}

func TestCategorizePodLogs(t *testing.T) {
	tests := []struct {
		name     string
		logs     string
		expected errorCategory
		snippet  string
	}{
		{
			// The hf CLI in huggingface_hub 2.x colours its error lines.
			name: "coloured matching line -> stripped line",
			logs: "Fetching 13 files: 0%\n\x1b[1m\x1b[31mError: Access denied. " +
				"Model 'meta-llama/Llama-3.2-1B-Instruct' requires approval.\x1b[0m\n",
			expected: errorCategoryAuth,
			snippet:  "Error: Access denied. Model 'meta-llama/Llama-3.2-1B-Instruct' requires approval.",
		},
		{
			name:     "coloured resource-not-found line -> stripped line",
			logs:     "\x1b[1m\x1b[31mError: Model 'does-not-exist/nope' not found.\x1b[0m\n",
			expected: errorCategoryResourceNotFound,
			snippet:  "Error: Model 'does-not-exist/nope' not found.",
		},
		{
			name: "no match -> last three lines, stripped",
			logs: "Fetching 13 files: 0%\nAttempt 1/2 with XET\n" +
				"\x1b[1m\x1b[31mError: Connection reset by peer.\x1b[0m\n" +
				"\x1b[33mWarning: retrying\x1b[0m\nGiving up\n",
			expected: errorCategoryUnknown,
			snippet:  "Error: Connection reset by peer.\nWarning: retrying\nGiving up",
		},
		{
			name:     "no match, fewer than three lines -> all lines",
			logs:     "\x1b[1mStarting download\x1b[0m\nKilled\n",
			expected: errorCategoryUnknown,
			snippet:  "Starting download\nKilled",
		},
		{
			name:     "empty logs -> no snippet",
			logs:     "",
			expected: errorCategoryUnknown,
			snippet:  "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, snippet := categorizePodLogs(tt.logs)
			if got != tt.expected {
				t.Errorf("categorizePodLogs() category = %v, want %v", got, tt.expected)
			}
			if snippet != tt.snippet {
				t.Errorf("categorizePodLogs() snippet = %q, want %q", snippet, tt.snippet)
			}
		})
	}
}
