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

// Package artifact implements the aimctl artifact commands, which work on
// AIMArtifacts and their cache PVCs.
package artifact

import (
	"github.com/spf13/cobra"

	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
)

// NewCommand returns the artifact command group.
func NewCommand(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "artifact",
		Short: "Work with AIMArtifacts and their cache PVCs",
		Long: `Work with AIMArtifacts and their cache PVCs.

Sideloading fills an artifact's cache PVC with model files from your machine,
for clusters that cannot download them. "sideload" does it in one go; the
"prepare", "upload" and "finalize" commands run its three phases separately,
for example to fill the PVC some other way.`,
	}
	cmd.AddCommand(
		newSideloadCommand(f),
		newPrepareCommand(f),
		newUploadCommand(f),
		newFinalizeCommand(f),
	)
	return cmd
}
