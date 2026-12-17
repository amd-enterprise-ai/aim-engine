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
	"strings"

	"github.com/spf13/cobra"

	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

const maxListedMismatches = 10

// VerifyOptions configures RunVerify.
type VerifyOptions struct {
	// Parallel is how many files to check at a time.
	Parallel int
	// RemoveCorrupt deletes the files whose checksum differs.
	RemoveCorrupt bool
}

func newVerifyCommand(f *cmdutil.Factory) *cobra.Command {
	opts := VerifyOptions{}
	cmd := &cobra.Command{
		Use:   "verify [MODEL_SOURCE...]",
		Short: "Check a bundle's files against the checksums in its lock file",
		Long: `Check a bundle's files against the checksums in its lock file, e.g. after
carrying the bundle to the air-gapped side. Needs no network.

With --remove-corrupt, files whose checksum differs are deleted, so that
"aimctl bundle fetch" downloads them again.`,
		Example: `  aimctl bundle verify -C ./my-bundle`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return RunVerify(cmd.Context(), f, Locate(cmd), args, opts)
		},
	}
	cmd.Flags().IntVar(&opts.Parallel, "parallel", DefaultParallel, "how many files to check at a time")
	cmd.Flags().BoolVar(&opts.RemoveCorrupt, "remove-corrupt", false, "delete files whose checksum differs, so fetch downloads them again")
	return cmd
}

// RunVerify checks the files of the named model sources of the bundle, or of
// all of them without names, as "aimctl bundle verify" does.
func RunVerify(ctx context.Context, f *cmdutil.Factory, b aimbundle.Bundle, names []string, opts VerifyOptions) error {
	console := f.Console
	lock, err := aimbundle.ReadLock(b.Dir)
	if err != nil {
		return err
	}
	sources, err := selectSources(lock, names)
	if err != nil {
		return err
	}

	transfer := console.StartTransfer("Verifying checksums", aimbundle.VerifyBytes(sources), totalFiles(sources))
	mismatches, err := aimbundle.Verify(ctx, b.Cache, sources, max(1, opts.Parallel), transfer)
	if err != nil {
		return transfer.Fail(err)
	}
	if len(mismatches) > 0 {
		err := transfer.Fail(fmt.Errorf("%s differ from the lock file: %s", ui.Count(len(mismatches), "file"), listMismatches(mismatches)))
		if opts.RemoveCorrupt {
			removeMismatched(console, lock, b.Cache, mismatches)
		}
		console.Hint("Download them again where there is network:", command(b, "fetch"))
		return err
	}
	transfer.Finish(fmt.Sprintf("All %s of %s match the lock file",
		ui.Count(totalFiles(sources), "file"), ui.Count(len(sources), "model source")))
	return nil
}

func listMismatches(mismatches []aimbundle.Mismatch) string {
	listed := make([]string, 0, min(len(mismatches), maxListedMismatches))
	for _, mismatch := range mismatches[:min(len(mismatches), maxListedMismatches)] {
		listed = append(listed, mismatch.String())
	}
	if more := len(mismatches) - len(listed); more > 0 {
		listed = append(listed, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(listed, "; ")
}

func removeMismatched(console *ui.Console, lock *aimbundle.Lock, store aimbundle.Store, mismatches []aimbundle.Mismatch) {
	removed := 0
	for _, mismatch := range mismatches {
		for _, source := range lock.Sources {
			if source.Name() != mismatch.Source {
				continue
			}
			for _, file := range source.Files {
				if file.Path == mismatch.Path && os.Remove(store.BlobPath(source, file)) == nil {
					removed++
				}
			}
		}
	}
	console.Warn("Removed %s", ui.Count(removed, "corrupt file"))
}
