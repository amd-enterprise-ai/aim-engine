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

package tui

import (
	"context"
	"fmt"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

// maxActivityLines bounds the history the activity pane keeps.
const maxActivityLines = 2000

// activity is the console output of the jobs, as a ui.Screen. Jobs write to it
// from their goroutine; the interface reads it when it redraws.
type activity struct {
	mu    sync.Mutex
	lines []string
	live  func(frame int) []string
	width int
}

func (a *activity) Println(line string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.lines = append(a.lines, line)
	if excess := len(a.lines) - maxActivityLines; excess > 0 {
		a.lines = a.lines[excess:]
	}
}

func (a *activity) SetLive(render func(frame int) []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.live = render
}

func (a *activity) Width() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return max(20, a.width)
}

func (a *activity) setWidth(width int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.width = width
}

// snapshot returns the finished lines followed by the running step or
// transfer, rendered at frame.
func (a *activity) snapshot(frame int) []string {
	a.mu.Lock()
	lines := append([]string(nil), a.lines...)
	render := a.live
	a.mu.Unlock()
	// render reads Width, so it must run without the lock.
	if render != nil {
		lines = append(lines, render(frame)...)
	}
	return lines
}

// job is a bundle command running in the background.
type job struct {
	title  string
	cancel context.CancelFunc
	// touchesCluster says whether the cluster view needs refreshing after it.
	touchesCluster bool
}

type jobDoneMsg struct {
	title    string
	err      error
	canceled bool
}

// jobFunc runs a bundle command with the factory the job gives it.
type jobFunc func(ctx context.Context, f *cmdutil.Factory) error

// startJob runs fn in the background with a console that writes to the
// activity pane, and returns the command that reports when it ends.
func startJob(ctx context.Context, out *activity, flags kube.Flags, title string, fn jobFunc) (*job, tea.Cmd) {
	ctx, cancel := context.WithCancel(ctx)
	console := ui.NewScreenConsole(out)
	out.Println("")
	out.Println(headingStyle.Render("▸ " + title))
	done := make(chan jobDoneMsg, 1)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				done <- jobDoneMsg{title: title, err: fmt.Errorf("%s crashed: %v", title, recovered)}
			}
		}()
		err := fn(ctx, &cmdutil.Factory{Console: console, Kube: &flags})
		switch {
		case err != nil && ctx.Err() != nil:
			console.Warn("Canceled; run it again to continue where it stopped")
			done <- jobDoneMsg{title: title, err: err, canceled: true}
			return
		case err != nil:
			console.Error(err)
		}
		done <- jobDoneMsg{title: title, err: err}
	}()
	wait := func() tea.Msg { return <-done }
	return &job{title: title, cancel: cancel}, wait
}
