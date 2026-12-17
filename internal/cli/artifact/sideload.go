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
	"fmt"

	"github.com/spf13/cobra"

	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
)

func newSideloadCommand(f *cmdutil.Factory) *cobra.Command {
	prepare := &prepareOptions{}
	upload := &uploadOptions{}
	finalize := &finalizeOptions{}
	cmd := &cobra.Command{
		Use:   "sideload NAME --source-uri URI --from DIR",
		Short: "Create an AIMArtifact from model files in a local directory",
		Long: `Create an AIMArtifact from model files in a local directory, without the
cluster downloading anything.

Runs "prepare", "upload" and "finalize" in one go: creates a paused artifact
and its cache PVC, copies the files into the PVC and hands the artifact to the
controller. AIMProfileCaches whose model source has the same sourceUri then use
the artifact instead of downloading. Rerunning after an interruption continues
with the same artifact; pass --clean to replace partially uploaded files.`,
		Example: `  hf download Qwen/Qwen3-0.6B --local-dir ./qwen3-0-6b
  aimctl artifact sideload qwen3-0-6b -n my-namespace \
    --source-uri hf://Qwen/Qwen3-0.6B --from ./qwen3-0-6b`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			console := f.Console
			directory, err := scanDirectory(ctx, console, upload.from)
			if err != nil {
				return err
			}
			cluster, err := f.Connect(ctx)
			if err != nil {
				return err
			}
			request, err := prepare.request(args[0], cluster.Namespace, directory.TotalBytes)
			if err != nil {
				return err
			}

			console.Heading("Prepare")
			if _, err := prepareArtifact(ctx, console, cluster, request); err != nil {
				return err
			}
			console.Heading("Upload")
			if err := uploadArtifactFiles(ctx, console, cluster, request.Name, directory, upload); err != nil {
				return err
			}
			console.Heading("Finalize")
			artifact, pvc, err := finalizeArtifact(ctx, console, cluster, request.Name, finalize)
			if err != nil {
				return err
			}
			printArtifactSummary(console, artifact, pvc)
			console.Hint(fmt.Sprintf("AIMProfileCaches in %s with model source %s now use this artifact.", artifact.Namespace, artifact.Spec.SourceURI))
			return nil
		},
	}
	prepare.addFlags(cmd.Flags(), "size of the model files (defaults to the size of --from)")
	upload.addFlags(cmd.Flags())
	finalize.addFlags(cmd.Flags())
	_ = cmd.MarkFlagRequired("source-uri")
	_ = cmd.MarkFlagRequired("from")
	return cmd
}
