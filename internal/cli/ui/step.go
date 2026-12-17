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

package ui

import (
	"context"
	"sync"
	"time"

	"charm.land/bubbles/v2/spinner"
)

// stepSpinner is the spinner shown next to a running step.
var stepSpinner = spinner.MiniDot

// StepUpdate replaces the detail shown after a running step's title, for
// example the phase of a pod the step is waiting for.
type StepUpdate func(detail string)

// StepFunc does the work of a step. It returns a one-line summary of what it
// found or did, which replaces the step's title once it finishes.
type StepFunc func(ctx context.Context, update StepUpdate) (summary string, err error)

// Step runs fn with a spinner and its title on screen, then replaces them
// with a check mark and fn's summary, or with a cross and the error. The
// returned error has already been reported, so Console.Error skips it.
func (c *Console) Step(ctx context.Context, title string, fn StepFunc) error {
	start := time.Now()
	var detailMu sync.Mutex
	detail := ""
	update := func(d string) {
		detailMu.Lock()
		changed := d != detail
		detail = d
		detailMu.Unlock()
		if changed && !c.interactive && d != "" {
			c.println("  " + mutedStyle.Render(d))
		}
	}

	if !c.interactive {
		c.println(mutedStyle.Render(symbolPending) + " " + title)
	}
	stop := c.animate(stepSpinner.FPS, func(frame int) []string {
		detailMu.Lock()
		defer detailMu.Unlock()
		line := accentStyle.Render(stepSpinner.Frames[frame%len(stepSpinner.Frames)]) + " " + title
		if detail != "" {
			line += mutedStyle.Render(" · " + detail)
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			line += mutedStyle.Render(" " + FormatDuration(elapsed))
		}
		return []string{line}
	})

	summary, err := fn(ctx, update)
	stop()
	if err != nil {
		c.println(errorStyle.Render(symbolFailure) + " " + title + ": " + errorStyle.Render(err.Error()))
		return reportedError{err}
	}
	c.println(successStyle.Render(symbolSuccess) + " " + summary + elapsedSuffix(time.Since(start)))
	return nil
}

// elapsedSuffix shows how long a step took when that is long enough to notice.
func elapsedSuffix(elapsed time.Duration) string {
	if elapsed < time.Second {
		return ""
	}
	return mutedStyle.Render(" (" + FormatDuration(elapsed) + ")")
}
