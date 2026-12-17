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

// Package cli implements aimctl, the command-line tool for AIM Engine.
//
// Commands are grouped by what they work on. Resource groups, such as
// "artifact", act on one kind of AIM resource and the Kubernetes objects it
// owns. Workflow groups, such as "bundle", compose resource commands across
// many resources. Each group lives in its own package under
// internal/cli and keeps domain logic in a package outside internal/cli, so
// other tools can reuse it.
package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/amd-enterprise-ai/aim-engine/internal/cli/artifact"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/bundle"
	bundletui "github.com/amd-enterprise-ai/aim-engine/internal/cli/bundle/tui"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

const (
	groupResources = "resources"
	groupWorkflows = "workflows"
)

// Execute runs aimctl with the process arguments and returns its exit code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	console := ui.NewConsole(os.Stderr)
	if err := NewRootCommand(console).ExecuteContext(ctx); err != nil {
		console.Error(err)
		return 1
	}
	return 0
}

// NewRootCommand returns the aimctl command with all its subcommands.
func NewRootCommand(console *ui.Console) *cobra.Command {
	factory := &cmdutil.Factory{Console: console, Kube: &kube.Flags{}}
	root := &cobra.Command{
		Use:           "aimctl",
		Short:         "Command-line tool for AIM Engine",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	factory.Kube.AddTo(root.PersistentFlags())

	root.AddGroup(
		&cobra.Group{ID: groupResources, Title: "Resource commands:"},
		&cobra.Group{ID: groupWorkflows, Title: "Workflow commands:"},
	)
	artifactCommand := artifact.NewCommand(factory)
	artifactCommand.GroupID = groupResources
	bundleCommand := bundle.NewCommand(factory)
	bundleCommand.GroupID = groupWorkflows
	bundleCommand.AddCommand(bundletui.NewCommand(factory))
	root.AddCommand(artifactCommand, bundleCommand, newVersionCommand())
	return root
}
