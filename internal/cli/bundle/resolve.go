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
	"path/filepath"

	"github.com/spf13/cobra"

	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

// ResolveOptions configures RunResolve.
type ResolveOptions struct {
	// Update pins every source at its latest revision instead of keeping the
	// pinned ones.
	Update bool
}

func newResolveCommand(f *cmdutil.Factory) *cobra.Command {
	opts := ResolveOptions{}
	cmd := &cobra.Command{
		Use:   "resolve",
		Short: "Find the model sources a bundle's resources need and pin them in its lock file",
		Long: `Find the model sources a bundle's resources need and pin them in its lock file.

Reads every AIM resource in the bundle's YAML files and resolves its model
sources the way the controller does. For image models it reads the profiles
inside the image from its registry, with the credentials of docker login or
podman login. For each source it reads the file list from the Hugging Face Hub
(or HF_ENDPOINT), selects the files a download Job would download, and writes
them with their sizes, checksums and the pinned revision to
aim-bundle.lock.yaml.

What the registries and the Hub answer is kept in the bundle's cache: the
profiles of an image digest and the files of a commit never change, so they are
read once. Rerunning keeps the revisions, tags and images already pinned, so
the files already fetched stay valid; pass --update to look the tags and
branches up again and move every source to its latest revision.`,
		Example: `  aimctl bundle resolve -C ./my-bundle
  HF_TOKEN=hf_... aimctl bundle resolve --update`,
		Args: NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return RunResolve(cmd.Context(), f, Locate(cmd), opts)
		},
	}
	cmd.Flags().BoolVar(&opts.Update, "update", false, "pin every source at its latest revision and read the images again, instead of keeping what the lock file pins")
	return cmd
}

// RunResolve resolves the model sources of the bundle and writes its lock
// file, as "aimctl bundle resolve" does.
func RunResolve(ctx context.Context, f *cmdutil.Factory, b aimbundle.Bundle, opts ResolveOptions) error {
	console := f.Console
	var documents []aimbundle.Document
	err := console.Step(ctx, "Reading resources in "+b.Dir, func(context.Context, ui.StepUpdate) (string, error) {
		var err error
		if documents, err = aimbundle.LoadDocuments(b); err != nil {
			return "", err
		}
		if len(documents) == 0 {
			return "", fmt.Errorf("found no resources in YAML files under %s", b.Dir)
		}
		files := map[string]bool{}
		for _, document := range documents {
			files[document.Path] = true
		}
		return fmt.Sprintf("Found %s in %s", ui.Count(len(documents), "resource"), ui.Count(len(files), "file")), nil
	})
	if err != nil {
		return err
	}

	var previous *aimbundle.Lock
	if !opts.Update {
		previous, _ = aimbundle.ReadLock(b.Dir)
	}
	var resolution *aimbundle.Resolution
	err = console.Step(ctx, "Resolving model sources", func(ctx context.Context, progress ui.StepUpdate) (string, error) {
		var err error
		images := &aimbundle.ImageLookup{Lock: previous, Store: b.Cache, Refresh: opts.Update, Progress: func(message string) { progress(message) }}
		if resolution, err = aimbundle.Resolve(ctx, documents, images); err != nil {
			return "", err
		}
		if len(resolution.Sources) == 0 {
			return "", fmt.Errorf("the resources declare no model sources aimctl can resolve")
		}
		summary := fmt.Sprintf("The resources need %s", ui.Count(len(resolution.Sources), "model source"))
		if len(resolution.Images) > 0 {
			summary += fmt.Sprintf(", including the profiles of %s", ui.Count(len(resolution.Images), "image"))
		}
		return summary, nil
	})
	if err != nil {
		if resolution != nil {
			printUnresolved(console, resolution.Unresolved)
		}
		return err
	}

	hub := aimbundle.NewHub()
	repositories := &aimbundle.CachedRepositories{Hub: hub, Store: b.Cache, Refresh: opts.Update}
	var lock *aimbundle.Lock
	err = console.Step(ctx, "Reading file lists from "+hub.Endpoint, func(ctx context.Context, progress ui.StepUpdate) (string, error) {
		var err error
		lock, err = aimbundle.BuildLock(ctx, resolution, repositories, previous, func(source aimbundle.Source) {
			progress(source.SourceURI)
		})
		if err != nil {
			return "", err
		}
		access := "read anonymously"
		switch {
		case repositories.Lookups == 0:
			access = "all from the cache"
		case hub.HasToken():
			access = "read with your Hugging Face token"
		}
		return fmt.Sprintf("Pinned %s, %s, %s, %s",
			ui.Count(len(lock.Sources), "model source"), ui.Count(totalFiles(lock.Sources), "file"),
			ui.Bold(ui.FormatBytes(totalBytes(lock.Sources))), access), nil
	})
	if err != nil {
		return err
	}
	if err := aimbundle.WriteLock(b.Dir, lock); err != nil {
		return err
	}
	console.Success("Wrote %s", filepath.Join(b.Dir, aimbundle.LockFileName))

	rows := make([][]string, 0, len(lock.Sources))
	for _, source := range lock.Sources {
		rows = append(rows, []string{
			source.Name(), shortRevision(source.Revision), fmt.Sprint(len(source.Files)),
			ui.FormatBytes(source.TotalBytes), describeFilter(source),
		})
	}
	if len(rows) > 0 {
		console.Table([]string{"MODEL SOURCE", "REVISION", "FILES", "SIZE", "FILES SELECTED BY"}, rows)
	}
	printUnresolved(console, lock.Unresolved)
	if len(lock.Sources) > 0 {
		console.Hint("Next: download the files:", command(b, "fetch"))
	}
	return nil
}

func describeFilter(source aimbundle.LockedSource) string {
	filter := source.FileFilter
	if filter == nil || (len(filter.Include) == 0 && len(filter.Exclude) == 0) {
		return ui.Muted("every file")
	}
	description := ""
	if len(filter.Include) > 0 {
		description = fmt.Sprintf("include %v", filter.Include)
	}
	if len(filter.Exclude) > 0 {
		if description != "" {
			description += ", "
		}
		description += fmt.Sprintf("exclude %v", filter.Exclude)
	}
	return ui.Muted(description)
}
