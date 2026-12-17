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

// Package cmdutil holds what every aimctl command shares: the console and the
// connection to the cluster.
package cmdutil

import (
	"context"
	"fmt"

	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

// Factory gives commands the console and the cluster selected by the global
// flags.
type Factory struct {
	Console *ui.Console
	Kube    *kube.Flags
}

// Connect connects to the cluster and reports which cluster and namespace the
// command works in.
func (f *Factory) Connect(ctx context.Context) (*kube.Cluster, error) {
	var cluster *kube.Cluster
	err := f.Console.Step(ctx, "Connecting to the cluster", func(ctx context.Context, _ ui.StepUpdate) (string, error) {
		connected, err := f.Kube.Connect()
		if err != nil {
			return "", err
		}
		cluster = connected
		return fmt.Sprintf("Connected to %s (Kubernetes %s), namespace %s",
			ui.Bold(connected.ContextName), connected.ServerVersion, ui.Bold(connected.Namespace)), nil
	})
	return cluster, err
}
