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

// Package tui is "aimctl bundle ui", a full-screen interface over the bundle
// commands. Every action runs the same function as its command, with the
// command's output shown in the activity pane, so the interface and the
// commands cannot drift apart.
package tui

import (
	"fmt"
	"os"

	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"
	"golang.org/x/term"

	bundlecli "github.com/amd-enterprise-ai/aim-engine/internal/cli/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
)

// NewCommand returns the "bundle ui" command.
func NewCommand(f *cmdutil.Factory) *cobra.Command {
	return &cobra.Command{
		Use:   "ui",
		Short: "Browse a bundle and resolve, fetch, verify, apply and load it interactively",
		Long: `Browse a bundle and resolve, fetch, verify, apply and load it interactively.

The Sources tab lists the bundle's model sources with what is on disk and which
namespaces already serve them. The Resources tab lists the AIM resources in the
bundle's YAML files, and the Cluster tab the AIMArtifacts in the cluster.

Each action runs the bundle command of the same name and shows its output: use
the interface with network access to resolve and fetch, and in the air-gapped
environment to verify, apply and load.`,
		Example: `  aimctl bundle ui -C ./my-bundle
  aimctl bundle ui --context air-gapped -n team-a`,
		Args: bundlecli.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			location := bundlecli.Locate(cmd)
			if info, err := os.Stat(location.Dir); err != nil {
				return err
			} else if !info.IsDir() {
				return fmt.Errorf("%s is not a directory", location.Dir)
			}
			if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
				return fmt.Errorf("the bundle UI needs an interactive terminal; in scripts, use the other bundle commands")
			}
			ctx := cmd.Context()
			_, err := tea.NewProgram(newModel(ctx, f.Kube, location), tea.WithContext(ctx)).Run()
			return err
		},
	}
}
