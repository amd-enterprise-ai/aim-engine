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
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"

	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
	"github.com/amd-enterprise-ai/aim-engine/internal/sideload"
)

// podCleanupTimeout bounds deleting the upload pod after the command was
// interrupted.
const podCleanupTimeout = 30 * time.Second

// maxListedMismatches caps how many differing files an error names.
const maxListedMismatches = 5

type uploadOptions struct {
	from  string
	clean bool
	image string
}

func (o *uploadOptions) addFlags(flags *pflag.FlagSet) {
	flags.StringVar(&o.from, "from", "", "local directory with the model files, e.g. from \"hf download --local-dir\" (required)")
	flags.BoolVar(&o.clean, "clean", false, "delete files already in the cache PVC, e.g. from an interrupted upload")
	flags.StringVar(&o.image, "image", "", "image of the upload pod, which needs sh, find, stat and tar (defaults to the artifact downloader image)")
}

func newUploadCommand(f *cmdutil.Factory) *cobra.Command {
	opts := &uploadOptions{}
	cmd := &cobra.Command{
		Use:   "upload NAME --from DIR",
		Short: "Copy model files from a local directory into a prepared artifact's cache PVC",
		Long: `Copy model files from a local directory into a prepared artifact's cache PVC.

The files are streamed through the Kubernetes API into a short-lived pod that
mounts the PVC, then checked by name and size. The artifact must still be
paused; run "aimctl artifact prepare" first.`,
		Example: `  hf download Qwen/Qwen3-0.6B --local-dir ./qwen3-0-6b
  aimctl artifact upload qwen3-0-6b --from ./qwen3-0-6b`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			directory, err := scanDirectory(ctx, f.Console, opts.from)
			if err != nil {
				return err
			}
			cluster, err := f.Connect(ctx)
			if err != nil {
				return err
			}
			return uploadArtifactFiles(ctx, f.Console, cluster, args[0], directory, opts)
		},
	}
	opts.addFlags(cmd.Flags())
	_ = cmd.MarkFlagRequired("from")
	return cmd
}

func scanDirectory(ctx context.Context, console *ui.Console, path string) (*sideload.LocalDirectory, error) {
	var directory *sideload.LocalDirectory
	err := console.Step(ctx, "Scanning "+path, func(context.Context, ui.StepUpdate) (string, error) {
		scanned, err := sideload.ScanDirectory(path)
		if err != nil {
			return "", err
		}
		directory = scanned
		return fmt.Sprintf("Found %s, %s, in %s", ui.Count(len(scanned.Files), "file"), ui.Bold(ui.FormatBytes(scanned.TotalBytes)), path), nil
	})
	return directory, err
}

func uploadArtifactFiles(
	ctx context.Context,
	console *ui.Console,
	cluster *kube.Cluster,
	name string,
	directory *sideload.LocalDirectory,
	opts *uploadOptions,
) error {
	target, err := fetchUploadTarget(ctx, console, cluster, name, directory)
	if err != nil {
		return err
	}
	pod, err := startUploadPod(ctx, console, cluster, target, opts.image)
	if pod != nil {
		defer removeUploadPod(ctx, console, cluster, pod)
	}
	if err != nil {
		return err
	}
	if err := checkCachePvcIsEmpty(ctx, console, cluster, pod, opts.clean); err != nil {
		return err
	}

	transfer := console.StartTransfer("Uploading", directory.TotalBytes, len(directory.Files))
	if err := sideload.UploadFiles(ctx, cluster, pod, directory, transfer); err != nil {
		return transfer.Fail(err)
	}
	transfer.Finish(fmt.Sprintf("Uploaded %s, %s", ui.Count(len(directory.Files), "file"), ui.Bold(ui.FormatBytes(directory.TotalBytes))))

	return verifyUploadedFiles(ctx, console, cluster, pod, directory)
}

// fetchUploadTarget checks that the artifact is paused and its cache PVC can
// hold the files.
func fetchUploadTarget(
	ctx context.Context,
	console *ui.Console,
	cluster *kube.Cluster,
	name string,
	directory *sideload.LocalDirectory,
) (*preparedArtifact, error) {
	target := &preparedArtifact{}
	err := console.Step(ctx, "Checking AIMArtifact "+name, func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		artifact, err := sideload.FetchArtifact(ctx, cluster.Client, cluster.Namespace, name)
		if err != nil {
			return "", err
		}
		if !sideload.IsPaused(artifact) {
			return "", fmt.Errorf("AIMArtifact %s is no longer paused, so the controller owns its cache PVC", name)
		}
		pvc, err := sideload.FetchCachePvc(ctx, cluster.Client, artifact)
		if err != nil {
			return "", err
		}
		if capacity := pvc.Spec.Resources.Requests.Storage().Value(); directory.TotalBytes > capacity {
			return "", fmt.Errorf("the files need %s but cache PVC %s holds %s; prepare the artifact with a larger --size",
				ui.FormatBytes(directory.TotalBytes), pvc.Name, ui.FormatBytes(capacity))
		}
		runtimeConfig, err := sideload.FetchRuntimeConfig(ctx, cluster.Client, artifact)
		if err != nil {
			return "", err
		}
		target.artifact, target.pvc, target.runtimeConfig = artifact, pvc, runtimeConfig
		return fmt.Sprintf("AIMArtifact %s is paused; cache PVC %s (%s)", ui.Bold(name), ui.Bold(pvc.Name), describePvc(pvc)), nil
	})
	return target, err
}

// startUploadPod creates the upload pod and waits for it to run. It returns
// the pod whenever it was created, so the caller can remove it.
func startUploadPod(
	ctx context.Context,
	console *ui.Console,
	cluster *kube.Cluster,
	target *preparedArtifact,
	imageOverride string,
) (*corev1.Pod, error) {
	image, err := sideload.ResolveUploadImage(target.artifact, target.runtimeConfig, imageOverride)
	if err != nil {
		return nil, err
	}
	pod := sideload.BuildUploadPod(target.artifact, target.runtimeConfig, target.pvc.Name, image)
	var created bool
	err = console.Step(ctx, "Starting the upload pod", func(ctx context.Context, update ui.StepUpdate) (string, error) {
		if err := sideload.CreateUploadPod(ctx, cluster.Client, pod, update); err != nil {
			return "", err
		}
		created = true
		if err := sideload.WaitForPodRunning(ctx, cluster.Client, pod, update); err != nil {
			return "", err
		}
		return fmt.Sprintf("Upload pod %s is running %s", ui.Bold(pod.Name), ui.Muted("("+image+")")), nil
	})
	if !created {
		return nil, err
	}
	return pod, err
}

func removeUploadPod(ctx context.Context, console *ui.Console, cluster *kube.Cluster, pod *corev1.Pod) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), podCleanupTimeout)
	defer cancel()
	_ = console.Step(ctx, "Removing the upload pod", func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		if err := sideload.DeletePod(ctx, cluster.Client, pod); err != nil {
			return "", err
		}
		return "Removed the upload pod " + pod.Name, nil
	})
}

// checkCachePvcIsEmpty refuses to upload into a PVC that already holds files,
// unless clean is set, in which case it deletes them.
func checkCachePvcIsEmpty(ctx context.Context, console *ui.Console, cluster *kube.Cluster, pod *corev1.Pod, clean bool) error {
	return console.Step(ctx, "Checking the cache PVC", func(ctx context.Context, update ui.StepUpdate) (string, error) {
		files, err := sideload.ListRemoteFiles(ctx, cluster, pod)
		if err != nil {
			return "", err
		}
		if len(files) == 0 {
			return "The cache PVC is empty", nil
		}
		var totalBytes int64
		for _, size := range files {
			totalBytes += size
		}
		existing := fmt.Sprintf("%s, %s", ui.Count(len(files), "file"), ui.FormatBytes(totalBytes))
		if !clean {
			return "", fmt.Errorf("the cache PVC already holds %s; pass --clean to replace them", existing)
		}
		update("removing " + existing)
		if err := sideload.ClearRemoteFiles(ctx, cluster, pod); err != nil {
			return "", err
		}
		return "Removed " + existing + " already in the cache PVC", nil
	})
}

func verifyUploadedFiles(
	ctx context.Context,
	console *ui.Console,
	cluster *kube.Cluster,
	pod *corev1.Pod,
	directory *sideload.LocalDirectory,
) error {
	return console.Step(ctx, "Checking the uploaded files", func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		remote, err := sideload.ListRemoteFiles(ctx, cluster, pod)
		if err != nil {
			return "", err
		}
		if mismatches := sideload.CompareFiles(directory, remote); len(mismatches) > 0 {
			return "", fmt.Errorf("the cache PVC differs from the local files in %s: %s", ui.Count(len(mismatches), "file"), listMismatches(mismatches))
		}
		return fmt.Sprintf("The cache PVC holds all %s with the right sizes", ui.Count(len(directory.Files), "file")), nil
	})
}

func listMismatches(mismatches []sideload.FileMismatch) string {
	listed := make([]string, 0, maxListedMismatches)
	for i, mismatch := range mismatches {
		if i == maxListedMismatches {
			listed = append(listed, fmt.Sprintf("and %d more", len(mismatches)-i))
			break
		}
		listed = append(listed, mismatch.String())
	}
	return strings.Join(listed, "; ")
}
