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
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	"github.com/amd-enterprise-ai/aim-engine/internal/utils"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimartifact"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimruntimeconfig"
)

const (
	uploadContainerName = "upload"
	// uploadMountPath is where the upload pod mounts the cache PVC. The download
	// Job writes the model files to the root of the PVC, and so does the upload.
	uploadMountPath  = "/data"
	podPollInterval  = time.Second
	lostAndFoundName = "lost+found"
)

// uploadPodCommand keeps the container idle until it is deleted, so files can
// be streamed into it with exec.
var uploadPodCommand = []string{"sh", "-c", "trap 'exit 0' TERM INT; while :; do sleep 1; done"}

// PodExecutor runs a command in a container and streams its input and output.
type PodExecutor interface {
	Exec(ctx context.Context, namespace, pod, container string, command []string, stdin io.Reader, stdout, stderr io.Writer) error
}

// ResolveUploadImage returns the image for the upload pod: override when set,
// otherwise the artifact downloader image the controller would use for this
// artifact. An air-gapped cluster has that image mirrored already.
func ResolveUploadImage(artifact *aimv1alpha2.AIMArtifact, runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon, override string) (string, error) {
	if override != "" {
		return override, nil
	}
	image := aimartifact.ResolveDownloadImage(asV1alpha1(artifact), runtimeConfig)
	if image == "" {
		return "", fmt.Errorf("no artifact downloader image is configured: pass --image, or set spec.artifact.modelDownloadImage in the AIMRuntimeConfig")
	}
	return image, nil
}

// BuildUploadPod builds the pod that receives the uploaded files. It runs with
// the download Job's security context, tolerations and resources, so the files
// get the same owner and the pod schedules where the Job would.
func BuildUploadPod(
	artifact *aimv1alpha2.AIMArtifact,
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon,
	pvcName, image string,
) *corev1.Pod {
	name, _ := utils.GenerateDerivedName([]string{artifact.Name, "upload"}, utils.WithHashSource(artifact.UID))
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: artifact.Namespace,
			Labels: map[string]string{
				constants.LabelK8sManagedBy:   SideloadedByValue,
				"app.kubernetes.io/component": "artifact-upload",
			},
			// Not a controller reference: the AIMArtifact controller must not
			// treat the pod as one of its own.
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: aimv1alpha2.GroupVersion.String(),
				Kind:       "AIMArtifact",
				Name:       artifact.Name,
				UID:        artifact.UID,
			}},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			TerminationGracePeriodSeconds: ptr.To(int64(5)),
			Tolerations:                   aimruntimeconfig.Tolerations(runtimeConfig),
			SecurityContext:               aimartifact.CacheWriterPodSecurityContext(),
			ImagePullSecrets:              artifact.Spec.ImagePullSecrets,
			Volumes: []corev1.Volume{{
				Name: "cache",
				VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: pvcName},
				},
			}},
			Containers: []corev1.Container{{
				Name:            uploadContainerName,
				Image:           image,
				ImagePullPolicy: aimartifact.PullPolicyForImage(image),
				Command:         uploadPodCommand,
				SecurityContext: utils.RestrictedContainerSecurityContext(),
				Resources:       aimartifact.ResolveDownloadJobResources(runtimeConfig),
				VolumeMounts:    []corev1.VolumeMount{{Name: "cache", MountPath: uploadMountPath}},
			}},
		},
	}
}

// WaitForPodRunning waits until the pod's container runs, reporting why it is
// still pending through onUpdate. It fails at once on errors that waiting does
// not fix, such as an image that cannot be pulled.
func WaitForPodRunning(ctx context.Context, c client.Client, pod *corev1.Pod, onUpdate func(detail string)) error {
	key := client.ObjectKeyFromObject(pod)
	return wait.PollUntilContextCancel(ctx, podPollInterval, true, func(ctx context.Context) (bool, error) {
		current := &corev1.Pod{}
		if err := c.Get(ctx, key, current); err != nil {
			return false, fmt.Errorf("fetch pod %s: %w", key, err)
		}
		switch current.Status.Phase {
		case corev1.PodRunning:
			return true, nil
		case corev1.PodSucceeded, corev1.PodFailed:
			return false, fmt.Errorf("pod %s stopped (%s) before the upload", key, current.Status.Phase)
		}
		detail, err := describePendingPod(current)
		if err != nil {
			return false, err
		}
		onUpdate(detail)
		return false, nil
	})
}

// describePendingPod says why a pod is not running yet, or returns an error
// when it never will without intervention.
func describePendingPod(pod *corev1.Pod) (string, error) {
	for _, status := range pod.Status.ContainerStatuses {
		waiting := status.State.Waiting
		if waiting == nil {
			continue
		}
		switch waiting.Reason {
		case "ErrImagePull", "ImagePullBackOff", "InvalidImageName":
			return "", fmt.Errorf("cannot pull image %s (%s): mirror it to a registry the cluster can reach, or pass --image", status.Image, waiting.Message)
		case "CreateContainerConfigError", "CreateContainerError":
			return "", fmt.Errorf("cannot start the upload container: %s", waiting.Message)
		}
		return waiting.Reason, nil
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodScheduled && condition.Status == corev1.ConditionFalse {
			// The scheduler retries a pod whose immediate-binding PVC is still
			// being provisioned; that is the normal first wait, not a problem.
			if strings.Contains(condition.Message, "unbound immediate PersistentVolumeClaims") {
				return "waiting for the cache PVC to be provisioned", nil
			}
			return "not scheduled: " + condition.Message, nil
		}
	}
	return string(pod.Status.Phase), nil
}

// CreateUploadPod creates the upload pod. An upload pod of the same artifact
// left behind by an interrupted run is deleted first, so the upload starts
// from a fresh pod; onUpdate reports that.
func CreateUploadPod(ctx context.Context, c client.Client, pod *corev1.Pod, onUpdate func(detail string)) error {
	err := c.Create(ctx, pod)
	if !apierrors.IsAlreadyExists(err) {
		return wrapPodError("create", pod, err)
	}
	existing := &corev1.Pod{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(pod), existing); err != nil {
		return wrapPodError("fetch", pod, err)
	}
	if !hasSameOwner(existing, pod) {
		return fmt.Errorf("pod %s/%s already exists and is not an upload pod of this artifact", pod.Namespace, pod.Name)
	}
	onUpdate("replacing the upload pod an interrupted run left behind")
	if err := c.Delete(ctx, existing, client.GracePeriodSeconds(0)); err != nil && !apierrors.IsNotFound(err) {
		return wrapPodError("delete", pod, err)
	}
	err = wait.PollUntilContextCancel(ctx, podPollInterval, true, func(ctx context.Context) (bool, error) {
		err := c.Get(ctx, client.ObjectKeyFromObject(pod), &corev1.Pod{})
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
	if err != nil {
		return wrapPodError("wait for the deletion of", pod, err)
	}
	return wrapPodError("create", pod, c.Create(ctx, pod))
}

// DeletePod deletes the upload pod, retrying until ctx ends, so a short loss
// of the API server connection does not leave the pod behind. It does not
// wait for the pod to stop.
func DeletePod(ctx context.Context, c client.Client, pod *corev1.Pod) error {
	var lastErr error
	err := wait.PollUntilContextCancel(ctx, podPollInterval, true, func(ctx context.Context) (bool, error) {
		lastErr = c.Delete(ctx, pod)
		return lastErr == nil || apierrors.IsNotFound(lastErr), nil
	})
	if err != nil && lastErr != nil {
		return wrapPodError("delete", pod, lastErr)
	}
	return err
}

func hasSameOwner(existing, desired client.Object) bool {
	existingRefs, desiredRefs := existing.GetOwnerReferences(), desired.GetOwnerReferences()
	return len(existingRefs) == 1 && len(desiredRefs) == 1 && existingRefs[0].UID == desiredRefs[0].UID
}

func wrapPodError(action string, pod *corev1.Pod, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s pod %s/%s: %w", action, pod.Namespace, pod.Name, err)
}

// ListRemoteFiles returns the size of every file in the cache PVC, keyed by
// path relative to the PVC root. It skips the filesystem's lost+found.
func ListRemoteFiles(ctx context.Context, executor PodExecutor, pod *corev1.Pod) (map[string]int64, error) {
	script := fmt.Sprintf(`cd %s && find . -path ./%s -prune -o -type f -exec stat -c '%%s %%n' {} +`, uploadMountPath, lostAndFoundName)
	var stdout, stderr bytes.Buffer
	if err := executor.Exec(ctx, pod.Namespace, pod.Name, uploadContainerName, []string{"sh", "-c", script}, nil, &stdout, &stderr); err != nil {
		return nil, fmt.Errorf("list files in the cache PVC: %w%s", err, stderrSuffix(&stderr))
	}
	return parseRemoteFileList(&stdout)
}

// parseRemoteFileList parses lines of "<size> ./<path>".
func parseRemoteFileList(output io.Reader) (map[string]int64, error) {
	files := map[string]int64{}
	scanner := bufio.NewScanner(output)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		sizeText, path, found := strings.Cut(line, " ")
		if !found {
			return nil, fmt.Errorf("unexpected file list line %q", line)
		}
		size, err := strconv.ParseInt(sizeText, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("unexpected file list line %q: %w", line, err)
		}
		files[strings.TrimPrefix(path, "./")] = size
	}
	return files, scanner.Err()
}

// ClearRemoteFiles deletes everything in the cache PVC except lost+found,
// which belongs to the filesystem.
func ClearRemoteFiles(ctx context.Context, executor PodExecutor, pod *corev1.Pod) error {
	script := fmt.Sprintf(`find %s -mindepth 1 -maxdepth 1 ! -name %s -exec rm -rf {} +`, uploadMountPath, lostAndFoundName)
	var stderr bytes.Buffer
	if err := executor.Exec(ctx, pod.Namespace, pod.Name, uploadContainerName, []string{"sh", "-c", script}, nil, nil, &stderr); err != nil {
		return fmt.Errorf("clear the cache PVC: %w%s", err, stderrSuffix(&stderr))
	}
	return nil
}

// UploadProgress receives upload progress: StartFile when a file begins and
// Add for every chunk of its bytes sent.
type UploadProgress interface {
	StartFile(index int, path string)
	Add(bytes int64)
}

// UploadFiles streams the files to the cache PVC as a tar archive, which tar
// in the upload pod unpacks.
func UploadFiles(ctx context.Context, executor PodExecutor, pod *corev1.Pod, directory *LocalDirectory, progress UploadProgress) error {
	reader, writer := io.Pipe()
	writeErr := make(chan error, 1)
	go func() {
		err := writeTarArchive(writer, directory, progress)
		_ = writer.CloseWithError(err)
		writeErr <- err
	}()

	var stderr bytes.Buffer
	command := []string{"tar", "-x", "-f", "-", "-C", uploadMountPath}
	execErr := executor.Exec(ctx, pod.Namespace, pod.Name, uploadContainerName, command, reader, nil, &stderr)
	// tar may exit without reading the archive's trailing padding; closing the
	// reader unblocks the writer, which then fails with errUploadStopped.
	_ = reader.CloseWithError(errUploadStopped)
	archiveErr := <-writeErr

	if archiveErr != nil && !errors.Is(archiveErr, errUploadStopped) {
		return fmt.Errorf("read local files: %w", archiveErr)
	}
	if execErr != nil {
		return fmt.Errorf("unpack files in the upload pod: %w%s", execErr, stderrSuffix(&stderr))
	}
	return nil
}

var errUploadStopped = errors.New("upload stopped")

func writeTarArchive(output io.Writer, directory *LocalDirectory, progress UploadProgress) error {
	archive := tar.NewWriter(output)
	for i, file := range directory.Files {
		progress.StartFile(i, file.Path)
		if err := writeTarEntry(archive, file, progress); err != nil {
			return err
		}
	}
	return archive.Close()
}

func writeTarEntry(archive *tar.Writer, file LocalFile, progress UploadProgress) error {
	source, err := os.Open(file.SourcePath)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()

	header := &tar.Header{
		Name:     file.Path,
		Mode:     0o644,
		Size:     file.Size,
		ModTime:  time.Now(),
		Typeflag: tar.TypeReg,
	}
	if err := archive.WriteHeader(header); err != nil {
		return err
	}
	written, err := io.Copy(archive, &countingReader{reader: source, progress: progress})
	if err != nil {
		return err
	}
	if written != file.Size {
		return fmt.Errorf("%s changed size while uploading", file.SourcePath)
	}
	return nil
}

type countingReader struct {
	reader   io.Reader
	progress UploadProgress
}

func (r *countingReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if n > 0 {
		r.progress.Add(int64(n))
	}
	return n, err
}

// FileMismatch is a local file the cache PVC does not hold as uploaded.
type FileMismatch struct {
	Path       string
	LocalSize  int64
	RemoteSize int64
	Missing    bool
}

func (m FileMismatch) String() string {
	if m.Missing {
		return m.Path + " is missing"
	}
	return fmt.Sprintf("%s has %d bytes instead of %d", m.Path, m.RemoteSize, m.LocalSize)
}

// CompareFiles returns the local files that are missing from the cache PVC or
// have a different size there, sorted by path.
func CompareFiles(directory *LocalDirectory, remote map[string]int64) []FileMismatch {
	var mismatches []FileMismatch
	for _, file := range directory.Files {
		size, found := remote[file.Path]
		switch {
		case !found:
			mismatches = append(mismatches, FileMismatch{Path: file.Path, LocalSize: file.Size, Missing: true})
		case size != file.Size:
			mismatches = append(mismatches, FileMismatch{Path: file.Path, LocalSize: file.Size, RemoteSize: size})
		}
	}
	sort.Slice(mismatches, func(i, j int) bool { return mismatches[i].Path < mismatches[j].Path })
	return mismatches
}

func stderrSuffix(stderr *bytes.Buffer) string {
	message := strings.TrimSpace(stderr.String())
	if message == "" {
		return ""
	}
	return ": " + message
}
