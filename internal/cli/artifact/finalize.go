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
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"

	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
	"github.com/amd-enterprise-ai/aim-engine/internal/sideload"
)

type finalizeOptions struct {
	timeout time.Duration
}

func (o *finalizeOptions) addFlags(flags *pflag.FlagSet) {
	flags.DurationVar(&o.timeout, "timeout", 3*time.Minute, "how long to wait for the controller to adopt the cache PVC")
}

func newFinalizeCommand(f *cmdutil.Factory) *cobra.Command {
	opts := &finalizeOptions{}
	cmd := &cobra.Command{
		Use:   "finalize NAME",
		Short: "Hand a filled artifact to the controller",
		Long: `Hand a filled artifact to the controller.

Marks the paused AIMArtifact Ready and resumes reconciliation. The controller
starts no download for a Ready artifact: it adopts the cache PVC, and
AIMProfileCaches whose model source has the artifact's sourceUri use it.
Finalize only an artifact whose PVC holds the complete model files.`,
		Example: `  aimctl artifact finalize qwen3-0-6b`,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			cluster, err := f.Connect(ctx)
			if err != nil {
				return err
			}
			artifact, pvc, err := finalizeArtifact(ctx, f.Console, cluster, args[0], opts)
			if err != nil {
				return err
			}
			printArtifactSummary(f.Console, artifact, pvc)
			return nil
		},
	}
	opts.addFlags(cmd.Flags())
	return cmd
}

func finalizeArtifact(
	ctx context.Context,
	console *ui.Console,
	cluster *kube.Cluster,
	name string,
	opts *finalizeOptions,
) (*aimv1alpha2.AIMArtifact, *corev1.PersistentVolumeClaim, error) {
	var artifact *aimv1alpha2.AIMArtifact
	var pvc *corev1.PersistentVolumeClaim
	err := console.Step(ctx, "Checking AIMArtifact "+name, func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		var err error
		if artifact, err = sideload.FetchArtifact(ctx, cluster.Client, cluster.Namespace, name); err != nil {
			return "", err
		}
		if pvc, err = sideload.FetchCachePvc(ctx, cluster.Client, artifact); err != nil {
			return "", err
		}
		if !sideload.IsPaused(artifact) {
			return fmt.Sprintf("AIMArtifact %s was already handed to the controller", ui.Bold(name)), nil
		}
		return fmt.Sprintf("AIMArtifact %s is paused; cache PVC %s exists", ui.Bold(name), ui.Bold(pvc.Name)), nil
	})
	if err != nil {
		return nil, nil, err
	}

	if sideload.IsPaused(artifact) {
		if err := handOverArtifact(ctx, console, cluster, artifact); err != nil {
			return nil, nil, err
		}
	}

	waitCtx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	err = console.Step(waitCtx, "Waiting for the controller to adopt the cache PVC", func(ctx context.Context, update ui.StepUpdate) (string, error) {
		adopted, err := sideload.WaitForAdoption(ctx, cluster.Client, artifact, pvc.Name, update)
		if err != nil {
			return "", err
		}
		artifact = adopted
		return fmt.Sprintf("AIMArtifact %s is Ready on %s, %s allocated, with no download Job",
			ui.Bold(name), ui.Bold(pvc.Name), adopted.Status.AllocatedSize.String()), nil
	})
	return artifact, pvc, err
}

// handOverArtifact marks the paused artifact Ready, then resumes
// reconciliation, in that order: resumed first, the controller would start a
// download.
func handOverArtifact(ctx context.Context, console *ui.Console, cluster *kube.Cluster, artifact *aimv1alpha2.AIMArtifact) error {
	err := console.Step(ctx, "Marking the AIMArtifact Ready", func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		if err := sideload.MarkReady(ctx, cluster.Client, artifact); err != nil {
			return "", err
		}
		return "Marked AIMArtifact " + ui.Bold(artifact.Name) + " Ready", nil
	})
	if err != nil {
		return err
	}
	return console.Step(ctx, "Resuming reconciliation", func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		if err := sideload.ResumeReconciliation(ctx, cluster.Client, artifact); err != nil {
			return "", err
		}
		return "Resumed reconciliation; the controller takes over", nil
	})
}
