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

package artifact

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"

	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
	"github.com/amd-enterprise-ai/aim-engine/internal/sideload"
)

// SideloadOptions configures Sideload.
type SideloadOptions struct {
	// UploadImage overrides the image of the upload pod.
	UploadImage string
	// Clean deletes files already in the cache PVC before uploading.
	Clean bool
	// AdoptionTimeout bounds the wait for the controller to adopt the PVC.
	AdoptionTimeout time.Duration
}

// Sideload creates the artifact request describes in cluster.Namespace, fills
// its cache PVC with directory and hands it to the controller, showing each
// step on console. Other command groups use it to sideload an artifact the way
// "aimctl artifact sideload" does.
func Sideload(
	ctx context.Context,
	console *ui.Console,
	cluster *kube.Cluster,
	request sideload.ArtifactRequest,
	directory *sideload.LocalDirectory,
	opts SideloadOptions,
) (*aimv1alpha2.AIMArtifact, *corev1.PersistentVolumeClaim, error) {
	if _, err := prepareArtifact(ctx, console, cluster, request); err != nil {
		return nil, nil, err
	}
	upload := &uploadOptions{clean: opts.Clean, image: opts.UploadImage}
	if err := uploadArtifactFiles(ctx, console, cluster, request.Name, directory, upload); err != nil {
		return nil, nil, err
	}
	timeout := opts.AdoptionTimeout
	if timeout == 0 {
		timeout = 3 * time.Minute
	}
	return finalizeArtifact(ctx, console, cluster, request.Name, &finalizeOptions{timeout: timeout})
}
