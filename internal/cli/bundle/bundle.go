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

// Package bundle holds the "aimctl bundle" commands, which prepare model
// weights for an air-gapped cluster and load them into it.
package bundle

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

// NewCommand returns the "bundle" command group.
func NewCommand(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "bundle",
		Short: "Prepare model weights for an air-gapped cluster and load them into it",
		Long: `Prepare model weights for an air-gapped cluster and load them into it.

A bundle is a directory of AIM resource YAMLs: AIMClusterModelSource,
AIM(Cluster)Model, AIM(Cluster)ProfileSet, AIM(Cluster)Profile and any others
you deploy. On a machine with network access, "resolve" finds the model sources
the resources need and pins them in aim-bundle.lock.yaml, and "fetch" downloads
their files into the bundle's cache.

Carry the directory to the air-gapped side. There, "verify" checks the files,
"apply" creates the resources and "load" sideloads every model source as an
AIMArtifact, which the AIMProfileCaches use instead of downloading.

The bundle is the current directory, or the one -C names. Its cache, .aimctl/
inside it unless --cache or AIMCTL_CACHE names another, holds the model files
in the layout of the Hugging Face hub cache and the results of registry and Hub
lookups, so they are not repeated.

"ui" runs the same steps from a full-screen interface.`,
		Example: `  # With network access
  aimctl bundle resolve -C ./my-bundle
  aimctl bundle fetch -C ./my-bundle

  # In the air-gapped environment
  cd my-bundle
  aimctl bundle verify
  aimctl bundle apply -n team-a --rewrite-registry docker.io=registry.internal:5000
  aimctl bundle load --namespaces team-a,team-b

  # Either side, interactively
  aimctl bundle ui -C ./my-bundle`,
	}
	cmd.PersistentFlags().StringP(dirFlag, "C", ".", "the bundle directory, with the resource YAMLs and the lock file")
	cmd.PersistentFlags().String(cacheFlag, "", "the cache directory (defaults to $AIMCTL_CACHE, else .aimctl in the bundle directory)")
	cmd.AddCommand(
		newResolveCommand(f),
		newStatusCommand(f),
		newFetchCommand(f),
		newVerifyCommand(f),
		newApplyCommand(f),
		newLoadCommand(f),
	)
	return cmd
}

const (
	dirFlag   = "dir"
	cacheFlag = "cache"
	// CacheEnv names the cache directory when --cache does not.
	CacheEnv = "AIMCTL_CACHE"
)

// Locate returns the bundle the -C and --cache flags of cmd name.
func Locate(cmd *cobra.Command) aimbundle.Bundle {
	dir, _ := cmd.Flags().GetString(dirFlag)
	cache, _ := cmd.Flags().GetString(cacheFlag)
	if cache == "" {
		cache = os.Getenv(CacheEnv)
	}
	return aimbundle.Open(dir, cache)
}

// bundleFlags repeats the -C and --cache flags that locate b, for hints.
func bundleFlags(b aimbundle.Bundle) string {
	flags := ""
	if filepath.Clean(b.Dir) != "." {
		flags += " -C " + b.Dir
	}
	if b.Cache != aimbundle.Open(b.Dir, "").Cache && os.Getenv(CacheEnv) != b.Cache.Root {
		flags += " --cache " + b.Cache.Root
	}
	return flags
}

// command is an aimctl bundle command line for hints.
func command(b aimbundle.Bundle, subcommand string, args ...string) string {
	line := "aimctl bundle " + subcommand + bundleFlags(b)
	if len(args) > 0 {
		line += " " + strings.Join(args, " ")
	}
	return ui.Command(line)
}

// NoArgs rejects arguments, pointing at -C for a bundle directory given the
// way earlier versions took it.
func NoArgs(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return fmt.Errorf("%q takes no arguments; to use the bundle in %s, pass -C %s", cmd.CommandPath(), args[0], args[0])
}

// selectSources returns the named sources of lock, or all of them.
func selectSources(lock *aimbundle.Lock, names []string) ([]aimbundle.LockedSource, error) {
	sources, err := lock.Select(names)
	if err != nil {
		for _, name := range names {
			if info, statErr := os.Stat(name); statErr == nil && info.IsDir() {
				return nil, fmt.Errorf("%w; to use the bundle in %s, pass -C %s", err, name, name)
			}
		}
	}
	return sources, err
}

func printUnresolved(console *ui.Console, issues []aimbundle.Issue) {
	if len(issues) == 0 {
		return
	}
	console.Warn("%s could not be resolved into model sources:", ui.Count(len(issues), "resource"))
	for _, issue := range issues {
		console.Hint(fmt.Sprintf("%s: %s", ui.Bold(issue.Resource), issue.Reason))
	}
}

func shortRevision(revision string) string {
	if len(revision) > 7 {
		return revision[:7]
	}
	return revision
}

func sourceNames(sources []aimbundle.LockedSource) string {
	names := make([]string, 0, len(sources))
	for _, source := range sources {
		names = append(names, source.Name())
	}
	return strings.Join(names, ", ")
}

func totalBytes(sources []aimbundle.LockedSource) int64 {
	var total int64
	for _, source := range sources {
		total += source.TotalBytes
	}
	return total
}

func totalFiles(sources []aimbundle.LockedSource) int {
	total := 0
	for _, source := range sources {
		total += len(source.Files)
	}
	return total
}
