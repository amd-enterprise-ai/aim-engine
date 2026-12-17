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

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
	"github.com/amd-enterprise-ai/aim-engine/internal/sideload"
	v1alpha1utils "github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/utils"
)

type prepareOptions struct {
	sourceURI         string
	size              string
	storageClassName  string
	runtimeConfigName string
	include           []string
	exclude           []string
}

func (o *prepareOptions) addFlags(flags *pflag.FlagSet, sizeUsage string) {
	flags.StringVar(&o.sourceURI, "source-uri", "", "sourceUri of the AIMProfile model source the artifact serves, e.g. hf://Qwen/Qwen3-0.6B (required)")
	flags.StringVar(&o.size, "size", "", sizeUsage)
	flags.StringVar(&o.storageClassName, "storage-class", "", "storage class of the cache PVC (defaults to the AIMRuntimeConfig's, then the cluster's)")
	flags.StringVar(&o.runtimeConfigName, "runtime-config", "", "AIMRuntimeConfig the artifact uses (defaults to \"default\")")
	flags.StringSliceVar(&o.include, "include", nil, "download filter glob the artifact declares; repeat for more (without one, it serves model sources with any filter)")
	flags.StringSliceVar(&o.exclude, "exclude", nil, "download filter glob to exclude; repeat for more")
}

// request builds the artifact request. defaultSize applies when --size is not
// set; zero means --size is required.
func (o *prepareOptions) request(name, namespace string, defaultSize int64) (sideload.ArtifactRequest, error) {
	size := *resource.NewQuantity(defaultSize, resource.BinarySI)
	if o.size != "" {
		parsed, err := resource.ParseQuantity(o.size)
		if err != nil {
			return sideload.ArtifactRequest{}, fmt.Errorf("invalid --size %q: %w", o.size, err)
		}
		size = parsed
	}
	var filter *aimv1alpha1.AIMDownloadFilter
	if len(o.include) > 0 || len(o.exclude) > 0 {
		filter = &aimv1alpha1.AIMDownloadFilter{Include: o.include, Exclude: o.exclude}
	}
	request := sideload.ArtifactRequest{
		Name:              name,
		Namespace:         namespace,
		SourceURI:         o.sourceURI,
		Size:              size,
		StorageClassName:  o.storageClassName,
		DownloadFilter:    filter,
		RuntimeConfigName: o.runtimeConfigName,
	}
	return request, request.Validate()
}

func newPrepareCommand(f *cmdutil.Factory) *cobra.Command {
	opts := &prepareOptions{}
	var from string
	cmd := &cobra.Command{
		Use:   "prepare NAME --source-uri URI (--from DIR | --size SIZE)",
		Short: "Create a paused AIMArtifact and an empty cache PVC for it",
		Long: `Create a paused AIMArtifact and an empty cache PVC for it.

The artifact is paused, so the controller starts no download. The PVC gets the
name, size, labels and owner reference the controller would give it, so the
controller adopts it once the artifact is finalized. Fill it with
"aimctl artifact upload", or with your own pod, then run "aimctl artifact finalize".

The artifact's size is the total size of the files in --from, which should be
the files you will upload. Pass --size instead when they are not on this machine.`,
		Example: `  aimctl artifact prepare qwen3-0-6b --source-uri hf://Qwen/Qwen3-0.6B --from ./qwen3-0-6b
  aimctl artifact prepare qwen3-0-6b --source-uri hf://Qwen/Qwen3-0.6B --size 1.5Gi`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			var localSize int64
			if from != "" {
				directory, err := scanDirectory(ctx, f.Console, from)
				if err != nil {
					return err
				}
				localSize = directory.TotalBytes
			}
			cluster, err := f.Connect(ctx)
			if err != nil {
				return err
			}
			request, err := opts.request(args[0], cluster.Namespace, localSize)
			if err != nil {
				return err
			}
			prepared, err := prepareArtifact(ctx, f.Console, cluster, request)
			if err != nil {
				return err
			}
			printArtifactSummary(f.Console, prepared.artifact, prepared.pvc)
			uploadFrom := from
			if uploadFrom == "" {
				uploadFrom = "DIR"
			}
			f.Console.Hint(
				"Next: fill the cache PVC, then hand the artifact to the controller:",
				ui.Command(fmt.Sprintf("aimctl artifact upload %s -n %s --from %s", request.Name, request.Namespace, uploadFrom)),
				ui.Command(fmt.Sprintf("aimctl artifact finalize %s -n %s", request.Name, request.Namespace)),
			)
			return nil
		},
	}
	opts.addFlags(cmd.Flags(), "size of the model files, e.g. 1.5Gi")
	cmd.Flags().StringVar(&from, "from", "", "local directory of the model files; the artifact's size is their total size")
	_ = cmd.MarkFlagRequired("source-uri")
	cmd.MarkFlagsOneRequired("from", "size")
	cmd.MarkFlagsMutuallyExclusive("from", "size")
	return cmd
}

// preparedArtifact is a paused artifact with its cache PVC.
type preparedArtifact struct {
	artifact      *aimv1alpha2.AIMArtifact
	runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon
	pvc           *corev1.PersistentVolumeClaim
}

func prepareArtifact(
	ctx context.Context,
	console *ui.Console,
	cluster *kube.Cluster,
	request sideload.ArtifactRequest,
) (*preparedArtifact, error) {
	prepared := &preparedArtifact{}
	err := console.Step(ctx, "Reading the AIMRuntimeConfig", func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		runtimeConfig, err := sideload.FetchRuntimeConfig(ctx, cluster.Client, sideload.BuildArtifact(request))
		prepared.runtimeConfig = runtimeConfig
		return describeRuntimeConfig(request.RuntimeConfigName, runtimeConfig), err
	})
	if err != nil {
		return nil, err
	}

	err = console.Step(ctx, "Creating the paused AIMArtifact "+request.Name, func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		artifact, created, err := sideload.CreateOrFetchArtifact(ctx, cluster.Client, request)
		if err != nil {
			return "", err
		}
		prepared.artifact = artifact
		if !created {
			return fmt.Sprintf("Found AIMArtifact %s from an earlier run, still paused", ui.Bold(artifact.Name)), nil
		}
		return fmt.Sprintf("Created AIMArtifact %s, paused so the controller starts no download", ui.Bold(artifact.Name)), nil
	})
	if err != nil {
		return nil, err
	}

	err = console.Step(ctx, "Creating the cache PVC", func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		desired, err := sideload.BuildCachePvc(prepared.artifact, prepared.runtimeConfig, cluster.Scheme)
		if err != nil {
			return "", err
		}
		pvc, created, err := sideload.CreateOrFetchCachePvc(ctx, cluster.Client, desired)
		if err != nil {
			return "", err
		}
		prepared.pvc = pvc
		verb := "Created"
		if !created {
			verb = "Found"
		}
		return fmt.Sprintf("%s cache PVC %s (%s)%s", verb, ui.Bold(pvc.Name), describePvc(pvc), describeBinding(ctx, cluster, pvc)), nil
	})
	if err != nil {
		return nil, err
	}
	return prepared, nil
}

func describeRuntimeConfig(name string, runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon) string {
	if name == "" {
		name = "default"
	}
	headroom := v1alpha1utils.GetPVCHeadroomPercent(runtimeConfig)
	if runtimeConfig == nil {
		return fmt.Sprintf("No AIMRuntimeConfig %q: the cache PVC uses the cluster's default storage class and %d%% headroom", name, headroom)
	}
	storageClass := "the cluster's default storage class"
	if className := v1alpha1utils.ResolveStorageClass("", runtimeConfig); className != "" {
		storageClass = "storage class " + className
	}
	return fmt.Sprintf("AIMRuntimeConfig %q: %s, %d%% PVC headroom", name, storageClass, headroom)
}

func describePvc(pvc *corev1.PersistentVolumeClaim) string {
	parts := []string{pvc.Spec.Resources.Requests.Storage().String()}
	for _, mode := range pvc.Spec.AccessModes {
		parts = append(parts, string(mode))
	}
	if pvc.Spec.StorageClassName != nil && *pvc.Spec.StorageClassName != "" {
		parts = append(parts, "storage class "+*pvc.Spec.StorageClassName)
	}
	return strings.Join(parts, ", ")
}

// describeBinding adds why a new PVC is still pending, when its storage class
// binds volumes only once a pod mounts them.
func describeBinding(ctx context.Context, cluster *kube.Cluster, pvc *corev1.PersistentVolumeClaim) string {
	if pvc.Status.Phase == corev1.ClaimBound {
		return ""
	}
	mode, err := sideload.FetchVolumeBindingMode(ctx, cluster.Client, pvc)
	if err == nil && mode == storagev1.VolumeBindingWaitForFirstConsumer {
		return ui.Muted(" · binds when first mounted")
	}
	return ""
}

func printArtifactSummary(console *ui.Console, artifact *aimv1alpha2.AIMArtifact, pvc *corev1.PersistentVolumeClaim) {
	console.Fields(
		[2]string{"AIMArtifact", artifact.Namespace + "/" + artifact.Name},
		[2]string{"Source", artifact.Spec.SourceURI},
		[2]string{"Cache PVC", pvc.Name + "  " + ui.Muted(describePvc(pvc))},
	)
}
