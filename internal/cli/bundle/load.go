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

package bundle

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/resource"

	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/artifact"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	"github.com/amd-enterprise-ai/aim-engine/internal/sideload"
)

// LoadOptions configures RunLoad.
type LoadOptions struct {
	// Namespaces to load into; empty means the namespace the factory connects
	// to.
	Namespaces []string
	// Clean deletes files already in a cache PVC before uploading.
	Clean bool
	// Image overrides the image of the upload pods.
	Image string
	// Timeout bounds the wait for the controller to adopt each cache PVC.
	Timeout time.Duration
}

// loadResult is what load did for one model source in one namespace.
type loadResult struct {
	namespace string
	source    string
	outcome   string
}

func newLoadCommand(f *cmdutil.Factory) *cobra.Command {
	opts := LoadOptions{}
	cmd := &cobra.Command{
		Use:   "load [MODEL_SOURCE...]",
		Short: "Sideload a bundle's model sources into the cluster as AIMArtifacts",
		Long: `Sideload a bundle's model sources into the cluster as AIMArtifacts, without
the cluster downloading anything.

For each model source and namespace, load skips the source if a Ready shared
AIMArtifact already serves it. Otherwise it creates a paused AIMArtifact with
the source's download filter, copies the source's files into its cache PVC and
hands it to the controller, as "aimctl artifact sideload" does. The
AIMProfileCaches of the source then use the artifact. Name model sources by
model ID or source URI to load only those.`,
		Example: `  aimctl bundle load -C ./my-bundle -n team-a
  aimctl bundle load Qwen/Qwen3-0.6B --namespaces team-a,team-b`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunLoad(cmd.Context(), f, Locate(cmd), args, opts)
		},
	}
	cmd.Flags().StringSliceVar(&opts.Namespaces, "namespaces", nil, "namespaces to load into (defaults to --namespace)")
	cmd.Flags().BoolVar(&opts.Clean, "clean", false, "delete files already in a cache PVC, e.g. from an interrupted load")
	cmd.Flags().StringVar(&opts.Image, "image", "", "image of the upload pods (defaults to the artifact downloader image)")
	cmd.Flags().DurationVar(&opts.Timeout, "timeout", 3*time.Minute, "how long to wait for the controller to adopt each cache PVC")
	return cmd
}

// RunLoad sideloads the named model sources of the bundle, or all of them
// without names, into each namespace, as "aimctl bundle load" does.
func RunLoad(ctx context.Context, f *cmdutil.Factory, b aimbundle.Bundle, names []string, opts LoadOptions) error {
	console := f.Console
	lock, err := aimbundle.ReadLock(b.Dir)
	if err != nil {
		return err
	}
	sources, err := selectSources(lock, names)
	if err != nil {
		return err
	}
	directories := map[string]*sideload.LocalDirectory{}
	err = console.Step(ctx, "Checking the bundle", func(context.Context, ui.StepUpdate) (string, error) {
		for _, source := range sources {
			directory, err := aimbundle.LocalDirectory(b.Cache, source)
			if err != nil {
				return "", fmt.Errorf("%w; fetch it first", err)
			}
			directories[source.SourceURI+source.Name()] = directory
		}
		return fmt.Sprintf("%s complete in the bundle: %s, %s",
			ui.Count(len(sources), "model source"), sourceNames(sources), ui.Bold(ui.FormatBytes(totalBytes(sources)))), nil
	})
	if err != nil {
		return err
	}

	cluster, err := f.Connect(ctx)
	if err != nil {
		return err
	}
	namespaces := opts.Namespaces
	if len(namespaces) == 0 {
		namespaces = []string{cluster.Namespace}
	}

	var results []loadResult
	var stale []string
	for _, namespace := range namespaces {
		target := *cluster
		target.Namespace = namespace
		for _, source := range sources {
			console.Heading(fmt.Sprintf("%s → %s", source.Name(), namespace))
			name, err := sideload.ArtifactNameFor(source.SourceURI, source.DownloadFilter)
			if err != nil {
				return err
			}

			var servedBy string
			err = console.Step(ctx, "Looking for AIMArtifacts that serve "+source.SourceURI, func(ctx context.Context, _ ui.StepUpdate) (string, error) {
				serving, err := sideload.FindServingArtifacts(ctx, target.Client, namespace, source.SourceURI, source.DownloadFilter)
				if err != nil {
					return "", err
				}
				for _, existing := range serving {
					if existing.Status.Status == constants.AIMStatusReady {
						servedBy = existing.Name
						return fmt.Sprintf("AIMArtifact %s already serves it and is Ready; nothing to load", ui.Bold(existing.Name)), nil
					}
				}
				for _, existing := range serving {
					if existing.Name != name {
						stale = append(stale, describeStale(existing))
					}
				}
				if len(serving) == 0 {
					return "No AIMArtifact serves it yet", nil
				}
				return fmt.Sprintf("%s serve it, none of them Ready", ui.Count(len(serving), "AIMArtifact")), nil
			})
			if err != nil {
				return err
			}
			if servedBy != "" {
				results = append(results, loadResult{namespace, source.Name(), "already served by " + servedBy})
				continue
			}

			request := sideload.ArtifactRequest{
				Name:                name,
				Namespace:           namespace,
				SourceURI:           source.SourceURI,
				ModelID:             source.ModelID,
				Size:                *resource.NewQuantity(source.TotalBytes, resource.BinarySI),
				DownloadFilter:      source.DownloadFilter,
				ExactDownloadFilter: true,
			}
			loaded, _, err := artifact.Sideload(ctx, console, &target, request, directories[source.SourceURI+source.Name()], artifact.SideloadOptions{
				UploadImage:     opts.Image,
				Clean:           opts.Clean,
				AdoptionTimeout: opts.Timeout,
			})
			if err != nil {
				return err
			}
			results = append(results, loadResult{namespace, source.Name(), "sideloaded as " + loaded.Name})
		}
	}

	rows := make([][]string, 0, len(results))
	for _, result := range results {
		rows = append(rows, []string{result.namespace, result.source, result.outcome})
	}
	console.Table([]string{"NAMESPACE", "MODEL SOURCE", "RESULT"}, rows)
	if len(stale) > 0 {
		console.Warn("These AIMArtifacts serve the same sources but are not Ready. AIMProfileCaches use the Ready ones; delete these once nothing needs them:")
		for _, line := range stale {
			console.Hint("• " + line)
		}
	}
	return nil
}

func describeStale(artifact aimv1alpha2.AIMArtifact) string {
	status := string(artifact.Status.Status)
	if status == "" {
		status = "no status yet"
	}
	return fmt.Sprintf("%s/%s (%s)", artifact.Namespace, artifact.Name, status)
}
