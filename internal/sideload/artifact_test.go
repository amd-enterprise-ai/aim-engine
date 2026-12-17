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
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
)

func TestBuildArtifactIsPausedAndServesAnyFilter(t *testing.T) {
	artifact := BuildArtifact(ArtifactRequest{
		Name:      "qwen",
		Namespace: "models",
		SourceURI: "hf://Qwen/Qwen3-0.6B",
		Size:      resource.MustParse("2Gi"),
	})
	if !IsPaused(artifact) {
		t.Error("artifact is not paused")
	}
	if artifact.Annotations[AnnotationSideloadedBy] != SideloadedByValue {
		t.Error("artifact is not marked as sideloaded")
	}
	filter := artifact.Spec.DownloadFilter
	if filter == nil || len(filter.Include) > 0 || len(filter.Exclude) > 0 {
		t.Errorf("download filter = %+v, want an empty filter", filter)
	}
	if artifact.Annotations[constants.AnnotationReconciliationPaused] != "true" {
		t.Error("pause annotation missing")
	}
}

func TestArtifactRequestValidateRequiresSize(t *testing.T) {
	request := ArtifactRequest{Name: "qwen", SourceURI: "hf://Qwen/Qwen3-0.6B"}
	if err := request.Validate(); err == nil {
		t.Error("expected an error without a size, which would start a size-check Job")
	}
	request.Size = resource.MustParse("1Gi")
	if err := request.Validate(); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}
