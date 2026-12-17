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
	"slices"

	"github.com/spf13/cobra"
	"k8s.io/apimachinery/pkg/api/meta"

	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

// ApplyOptions configures RunApply.
type ApplyOptions struct {
	// Rewrites point image references at the registries the cluster pulls
	// from.
	Rewrites []aimbundle.RegistryRewrite
	// DryRun validates with the API server without changing anything.
	DryRun bool
	// Include, when set, applies only the resources it returns true for.
	Include func(aimbundle.Document) bool
}

func newApplyCommand(f *cmdutil.Factory) *cobra.Command {
	var rewriteFlags []string
	opts := ApplyOptions{}
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Create or update a bundle's resources in the cluster",
		Long: `Create or update every resource in a bundle's YAML files with server-side
apply, as field manager "aimctl". Namespaced resources that name no namespace
go to the --namespace one.

--rewrite-registry points image references at the registry the cluster pulls
from: the image and baseImage fields of every resource, and the registry and
images of AIMClusterModelSources. Images without a registry are on docker.io.`,
		Example: `  aimctl bundle apply -C ./my-bundle -n team-a
  aimctl bundle apply -n team-a --rewrite-registry docker.io=registry.internal:5000 --dry-run`,
		Args: NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			for _, value := range rewriteFlags {
				rewrite, err := aimbundle.ParseRegistryRewrite(value)
				if err != nil {
					return err
				}
				opts.Rewrites = append(opts.Rewrites, rewrite)
			}
			return RunApply(cmd.Context(), f, Locate(cmd), opts)
		},
	}
	cmd.Flags().StringArrayVar(&rewriteFlags, "rewrite-registry", nil, "FROM=TO: pull images of registry FROM from TO instead; repeat for more")
	cmd.Flags().BoolVar(&opts.DryRun, "dry-run", false, "validate with the API server without changing anything")
	return cmd
}

// RunApply creates or updates the resources of the bundle, as
// "aimctl bundle apply" does.
func RunApply(ctx context.Context, f *cmdutil.Factory, b aimbundle.Bundle, opts ApplyOptions) error {
	console := f.Console
	documents, err := aimbundle.LoadDocuments(b)
	if err != nil {
		return err
	}
	if len(documents) == 0 {
		return fmt.Errorf("found no resources in YAML files under %s", b.Dir)
	}
	if opts.Include != nil {
		documents = slices.DeleteFunc(documents, func(document aimbundle.Document) bool { return !opts.Include(document) })
		if len(documents) == 0 {
			return fmt.Errorf("none of the resources under %s is included", b.Dir)
		}
	}
	cluster, err := f.Connect(ctx)
	if err != nil {
		return err
	}

	title, verb := "Applying", "Applied"
	if opts.DryRun {
		title, verb = "Checking (server-side dry run)", "Checked"
	}
	var applied []string
	rewritten := 0
	err = console.Step(ctx, fmt.Sprintf("%s %s", title, ui.Count(len(documents), "resource")), func(ctx context.Context, update ui.StepUpdate) (string, error) {
		for _, document := range documents {
			update(document.Ref())
			namespaced, err := cluster.Client.IsObjectNamespaced(document.Object)
			if meta.IsNoMatchError(err) {
				return "", fmt.Errorf("%s in %s: the cluster has no %s resource; is AIM Engine installed?", document.Ref(), document.Path, document.Object.GetKind())
			}
			if err != nil {
				return "", fmt.Errorf("%s in %s: %w", document.Ref(), document.Path, err)
			}
			object, changed := aimbundle.PrepareForApply(document, cluster.Namespace, namespaced, opts.Rewrites)
			if err := aimbundle.Apply(ctx, cluster.Client, object, opts.DryRun); err != nil {
				return "", fmt.Errorf("%s in %s: %w", document.Ref(), document.Path, err)
			}
			rewritten += changed
			applied = append(applied, aimbundle.Document{Path: document.Path, Object: object}.Ref())
		}
		summary := fmt.Sprintf("%s %s in %s", verb, ui.Count(len(applied), "resource"), cluster.ContextName)
		if len(opts.Rewrites) > 0 {
			summary += fmt.Sprintf(", %s rewritten", ui.Count(rewritten, "image reference"))
		}
		return summary, nil
	})
	if err != nil {
		return err
	}
	for _, ref := range applied {
		console.Hint("• " + ref)
	}
	return nil
}
