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
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

// DefaultParallel is how many files fetch and verify handle at a time.
const DefaultParallel = 4

// FetchOptions configures RunFetch.
type FetchOptions struct {
	// Parallel is how many files to download at a time.
	Parallel int
	// HuggingFaceCache is the hub cache to take files from instead of
	// downloading them; empty finds the one of the Hugging Face tools.
	HuggingFaceCache string
	// NoHuggingFaceCache downloads every file, taking none from a hub cache.
	NoHuggingFaceCache bool
}

func newFetchCommand(f *cmdutil.Factory) *cobra.Command {
	opts := FetchOptions{}
	cmd := &cobra.Command{
		Use:   "fetch [MODEL_SOURCE...]",
		Short: "Download the files of a bundle's model sources",
		Long: `Download the files of a bundle's model sources into its cache, at the
revisions the lock file pins, checking every file's checksum.

The cache has the layout of the Hugging Face hub cache. Files the hub cache of
the Hugging Face tools on this machine already has are linked or copied from
there instead of downloaded, after checking their checksum. That cache is
found the way the Hugging Face tools find it (HF_HUB_CACHE, else HF_HOME/hub,
else ~/.cache/huggingface/hub); pass --hf-cache to take files from another
one, or --no-hf-cache to download every file.

Downloads only what is missing: rerun it after an interruption and it resumes
partial files. Name model sources by model ID or source URI to fetch only
those; without names it fetches every source.`,
		Example: `  aimctl bundle fetch -C ./my-bundle
  aimctl bundle fetch Qwen/Qwen3-0.6B --parallel 8
  aimctl bundle fetch --hf-cache /data/huggingface/hub`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunFetch(cmd.Context(), f, Locate(cmd), args, opts)
		},
	}
	cmd.Flags().IntVar(&opts.Parallel, "parallel", DefaultParallel, "how many files to download at a time")
	cmd.Flags().StringVar(&opts.HuggingFaceCache, "hf-cache", "", "Hugging Face hub cache to take files from instead of downloading them (default: HF_HUB_CACHE, else HF_HOME/hub, else ~/.cache/huggingface/hub)")
	cmd.Flags().BoolVar(&opts.NoHuggingFaceCache, "no-hf-cache", false, "download every file, taking none from a Hugging Face hub cache")
	cmd.MarkFlagsMutuallyExclusive("hf-cache", "no-hf-cache")
	return cmd
}

// RunFetch downloads the missing files of the named model sources of the
// bundle, or of all of them without names, as "aimctl bundle fetch" does.
func RunFetch(ctx context.Context, f *cmdutil.Factory, b aimbundle.Bundle, names []string, opts FetchOptions) error {
	console := f.Console
	lock, err := aimbundle.ReadLock(b.Dir)
	if err != nil {
		return err
	}
	sources, err := selectSources(lock, names)
	if err != nil {
		return err
	}

	plan := aimbundle.PlanFetch(b.Cache, sources)
	if len(plan.Items) == 0 {
		if err := linkSnapshots(b.Cache, sources); err != nil {
			return err
		}
		console.Success("All %s are already in %s, %s", ui.Count(len(sources), "model source"), b.Cache.Root, ui.Bold(ui.FormatBytes(totalBytes(sources))))
		return nil
	}
	if err := os.MkdirAll(b.Cache.Root, 0o755); err != nil {
		return err
	}
	if free, ok := freeBytes(b.Cache.Root); ok && free < plan.Bytes {
		return fmt.Errorf("the download needs %s, but only %s is free on %s", ui.FormatBytes(plan.Bytes), ui.FormatBytes(free), b.Cache.Root)
	}

	reuseFrom, err := hubCacheToReuse(opts)
	if err != nil {
		return err
	}
	hub := aimbundle.NewHub()
	title := "Downloading from " + hub.Host()
	if slices.ContainsFunc(sources, reuseFrom.Has) {
		console.Hint(describeHubCache(reuseFrom))
		title = "Fetching from " + hub.Host() + " and the Hugging Face cache"
	}
	transfer := console.StartTransfer(title, plan.Bytes, len(plan.Items))
	result, err := aimbundle.Fetch(ctx, b.Cache, plan, hub, reuseFrom.Dir, max(1, opts.Parallel), transfer)
	if linkErr := linkSnapshots(b.Cache, sources); err == nil {
		err = linkErr
	}
	if err != nil {
		err = transfer.Fail(err)
		console.Hint("Rerun the same command to resume; finished files are kept.")
		return err
	}
	var done []string
	if downloaded := len(plan.Items) - result.Reused; downloaded > 0 {
		done = append(done, fmt.Sprintf("downloaded %s, %s,", ui.Count(downloaded, "file"), ui.Bold(ui.FormatBytes(plan.Bytes-result.ReusedBytes))))
	}
	if result.Reused > 0 {
		done = append(done, fmt.Sprintf("took %s, %s, from %s", ui.Count(result.Reused, "file"), ui.Bold(ui.FormatBytes(result.ReusedBytes)), reuseFrom.Dir))
	}
	summary := strings.Join(done, " and ") + " for " + ui.Count(len(sources), "model source")
	transfer.Finish(strings.ToUpper(summary[:1]) + summary[1:])
	console.Hint("Next, in the air-gapped environment:",
		command(b, "verify"),
		command(b, "apply", "-n NAMESPACE"),
		command(b, "load", "--namespaces NAMESPACE"),
	)
	return nil
}

// hubCacheToReuse is the hub cache fetch takes files from, with an empty Dir
// for none. A cache named with --hf-cache must exist; the one of the Hugging
// Face tools is skipped when it does not.
func hubCacheToReuse(opts FetchOptions) (aimbundle.HuggingFaceHub, error) {
	switch {
	case opts.NoHuggingFaceCache:
		return aimbundle.HuggingFaceHub{}, nil
	case opts.HuggingFaceCache != "":
		if info, err := os.Stat(opts.HuggingFaceCache); err != nil {
			return aimbundle.HuggingFaceHub{}, fmt.Errorf("--hf-cache: %w", err)
		} else if !info.IsDir() {
			return aimbundle.HuggingFaceHub{}, fmt.Errorf("--hf-cache: %s is not a directory", opts.HuggingFaceCache)
		}
		return aimbundle.HuggingFaceHub{Dir: opts.HuggingFaceCache, SetBy: "--hf-cache"}, nil
	}
	found := aimbundle.HuggingFaceCache()
	if info, err := os.Stat(found.Dir); found.Dir == "" || err != nil || !info.IsDir() {
		return aimbundle.HuggingFaceHub{}, nil
	}
	return found, nil
}

func describeHubCache(cache aimbundle.HuggingFaceHub) string {
	origin := "the default location of the Hugging Face tools"
	if cache.SetBy != "" {
		origin = "set by " + cache.SetBy
	}
	return fmt.Sprintf("Taking the files the Hugging Face cache %s already has (%s); --no-hf-cache downloads every file.", cache.Dir, origin)
}

// linkSnapshots makes the files of sources appear in their snapshot
// directories, for Hugging Face tools.
func linkSnapshots(store aimbundle.Store, sources []aimbundle.LockedSource) error {
	for _, source := range sources {
		if err := store.LinkSnapshot(source); err != nil {
			return fmt.Errorf("link the files of %s: %w", source.Name(), err)
		}
	}
	return nil
}
