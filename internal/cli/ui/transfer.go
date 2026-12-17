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
	"fmt"
	"sync"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/lipgloss/v2"
)

const (
	transferRedrawInterval = 100 * time.Millisecond
	// transferRateWindow is how far back the rate looks, long enough to smooth
	// out bursts and short enough to follow a real change in throughput.
	transferRateWindow = 5 * time.Second
	// transferLogInterval spaces the progress lines on a non-interactive console.
	transferLogInterval = 10 * time.Second
	transferBarMaxWidth = 40
)

// Transfer shows the progress of a long copy: a bar, the bytes copied, the
// current rate, the time left and the file being copied. Its methods are safe
// to call from the goroutine doing the copy while the console redraws.
type Transfer struct {
	console    *Console
	title      string
	totalBytes int64
	totalFiles int
	start      time.Time
	bar        progress.Model
	stop       func()

	mu          sync.Mutex
	copiedBytes int64
	fileIndex   int
	fileName    string
	activeFiles []string
	doneFiles   int
	samples     []rateSample
	lastLogged  time.Time
}

type rateSample struct {
	at    time.Time
	bytes int64
}

// StartTransfer shows a transfer of totalBytes in totalFiles files until
// Finish or Fail is called.
func (c *Console) StartTransfer(title string, totalBytes int64, totalFiles int) *Transfer {
	t := &Transfer{
		console:    c,
		title:      title,
		totalBytes: totalBytes,
		totalFiles: totalFiles,
		start:      time.Now(),
		bar: progress.New(
			progress.WithColors(lipgloss.Color("#00B4D8"), lipgloss.Color("#7B61FF")),
			progress.WithoutPercentage(),
		),
	}
	t.lastLogged = t.start
	if !c.interactive {
		c.println(mutedStyle.Render(symbolPending) + " " + fmt.Sprintf("%s %s in %s", title, FormatBytes(totalBytes), Count(totalFiles, "file")))
	}
	t.stop = c.animate(transferRedrawInterval, t.render)
	return t
}

// StartFile records that the copy moved on to the file at index (counting
// from zero).
func (t *Transfer) StartFile(index int, name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.fileIndex = index
	t.fileName = name
}

// FileStarted records that a file started copying, alongside any others in
// progress. Use it instead of StartFile when files are copied in parallel.
func (t *Transfer) FileStarted(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.activeFiles = append(t.activeFiles, name)
}

// FileFinished records that a file FileStarted reported is done.
func (t *Transfer) FileFinished(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, active := range t.activeFiles {
		if active == name {
			t.activeFiles = append(t.activeFiles[:i], t.activeFiles[i+1:]...)
			break
		}
	}
	t.doneFiles++
}

// Add records n more bytes copied.
func (t *Transfer) Add(n int64) {
	t.mu.Lock()
	t.copiedBytes += n
	t.recordSample(time.Now())
	logDue := !t.console.interactive && time.Since(t.lastLogged) >= transferLogInterval
	if logDue {
		t.lastLogged = time.Now()
	}
	t.mu.Unlock()
	if logDue {
		t.console.println("  " + mutedStyle.Render(t.statusLine()))
	}
}

// Finish replaces the transfer with a summary of what was copied.
func (t *Transfer) Finish(summary string) {
	t.stop()
	elapsed := time.Since(t.start)
	average := ""
	if seconds := elapsed.Seconds(); seconds > 0 {
		average = mutedStyle.Render(" · average " + FormatRate(float64(t.totalBytes)/seconds))
	}
	t.console.println(successStyle.Render(symbolSuccess) + " " + summary + elapsedSuffix(elapsed) + average)
}

// Fail replaces the transfer with the error that stopped it and how far it
// got. The returned error has already been reported.
func (t *Transfer) Fail(err error) error {
	t.stop()
	t.mu.Lock()
	copied := t.copiedBytes
	t.mu.Unlock()
	t.console.println(errorStyle.Render(symbolFailure) + " " + t.title + " failed after " +
		FormatBytes(copied) + " of " + FormatBytes(t.totalBytes) + ": " + errorStyle.Render(err.Error()))
	return reportedError{err}
}

func (t *Transfer) render(frame int) []string {
	t.mu.Lock()
	percent := t.fraction()
	t.mu.Unlock()

	// The spinner, the gaps and the percentage take 10 columns besides the title.
	t.bar.SetWidth(min(transferBarMaxWidth, max(10, t.console.width()-lipgloss.Width(t.title)-10)))
	spin := accentStyle.Render(stepSpinner.Frames[frame%len(stepSpinner.Frames)])
	header := fmt.Sprintf("%s %s  %s  %s", spin, t.title, t.bar.ViewAs(percent), boldStyle.Render(fmt.Sprintf("%3.0f%%", percent*100)))
	return []string{header, "  " + t.statusLine()}
}

// statusLine describes progress in words: bytes, rate, time left and file.
func (t *Transfer) statusLine() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.recordSample(time.Now())
	rate := t.rate()

	line := fmt.Sprintf("%s / %s", FormatBytes(t.copiedBytes), FormatBytes(t.totalBytes))
	if !t.console.interactive {
		line = fmt.Sprintf("%3.0f%% · %s", t.fraction()*100, line)
	}
	if rate > 0 {
		remaining := time.Duration(float64(t.totalBytes-t.copiedBytes) / rate * float64(time.Second))
		line += " · " + FormatRate(rate) + " · " + FormatDuration(remaining) + " left"
	}
	switch {
	case t.fileName != "":
		line += " · " + mutedStyle.Render(fmt.Sprintf("file %d/%d ", t.fileIndex+1, t.totalFiles)) + accentStyle.Render(t.fileName)
	case len(t.activeFiles) > 0:
		line += " · " + mutedStyle.Render(fmt.Sprintf("%d/%d files done · ", t.doneFiles, t.totalFiles)) + accentStyle.Render(t.activeFiles[0])
		if more := len(t.activeFiles) - 1; more > 0 {
			line += mutedStyle.Render(fmt.Sprintf(" +%d more", more))
		}
	}
	return line
}

func (t *Transfer) fraction() float64 {
	if t.totalBytes <= 0 {
		return 1
	}
	return float64(t.copiedBytes) / float64(t.totalBytes)
}

// recordSample adds the current byte count to the rate history, at most once
// per redraw interval, and drops samples older than the rate window.
func (t *Transfer) recordSample(now time.Time) {
	if n := len(t.samples); n > 0 && now.Sub(t.samples[n-1].at) < transferRedrawInterval {
		return
	}
	t.samples = append(t.samples, rateSample{at: now, bytes: t.copiedBytes})
	cutoff := now.Add(-transferRateWindow)
	first := 0
	for first < len(t.samples)-1 && t.samples[first].at.Before(cutoff) {
		first++
	}
	t.samples = t.samples[first:]
}

// rate is the average throughput over the samples in the rate window, in
// bytes per second, or zero until there is enough history to tell.
func (t *Transfer) rate() float64 {
	if len(t.samples) < 2 {
		return 0
	}
	oldest, newest := t.samples[0], t.samples[len(t.samples)-1]
	seconds := newest.at.Sub(oldest.at).Seconds()
	if seconds < 0.5 {
		return 0
	}
	return float64(newest.bytes-oldest.bytes) / seconds
}
