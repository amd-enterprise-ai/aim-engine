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
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

type recordingScreen struct {
	mu    sync.Mutex
	lines []string
	live  func(frame int) []string
}

func (s *recordingScreen) Println(line string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lines = append(s.lines, ansi.Strip(line))
}

func (s *recordingScreen) SetLive(render func(frame int) []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live = render
}

func (s *recordingScreen) Width() int { return 80 }

func (s *recordingScreen) liveLines() []string {
	s.mu.Lock()
	render := s.live
	s.mu.Unlock()
	if render == nil {
		return nil
	}
	return render(0)
}

func TestScreenConsoleShowsStepsLiveThenAsFinishedLines(t *testing.T) {
	screen := &recordingScreen{}
	console := NewScreenConsole(screen)

	var whileRunning []string
	err := console.Step(context.Background(), "Copying", func(_ context.Context, update StepUpdate) (string, error) {
		update("file 1")
		whileRunning = screen.liveLines()
		return "Copied", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(whileRunning) != 1 || !strings.Contains(ansi.Strip(whileRunning[0]), "Copying · file 1") {
		t.Errorf("live lines while running = %q", whileRunning)
	}
	if live := screen.liveLines(); live != nil {
		t.Errorf("live lines after the step = %q, want none", live)
	}

	failed := errors.New("disk full")
	if err := console.Step(context.Background(), "Writing", func(context.Context, StepUpdate) (string, error) {
		return "", failed
	}); !errors.Is(err, failed) {
		t.Fatalf("Step error = %v", err)
	}
	console.Fields([2]string{"Size", "1 MiB"})

	want := []string{"✓ Copied", "✗ Writing: disk full", "", "  Size  1 MiB"}
	if strings.Join(screen.lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("lines = %q, want %q", screen.lines, want)
	}
}
