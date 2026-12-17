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
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const (
	escapeClearLine  = "\x1b[2K"
	escapeHideCursor = "\x1b[?25l"
	escapeShowCursor = "\x1b[?25h"
)

// animation redraws a fixed block of lines at the bottom of the terminal until
// it is stopped, then erases the block so the caller can print the outcome in
// its place.
type animation struct {
	console *Console
	render  func(frame int) []string
	drawn   int
	stop    chan struct{}
	stopped chan struct{}
}

// animate starts redrawing the lines render returns every interval. It does
// nothing when the console is not interactive. The returned function stops the
// animation and erases it; it is safe to call more than once.
func (c *Console) animate(interval time.Duration, render func(frame int) []string) (stop func()) {
	if !c.interactive {
		return func() {}
	}
	if c.screen != nil {
		c.screen.SetLive(render)
		var once sync.Once
		return func() { once.Do(func() { c.screen.SetLive(nil) }) }
	}
	a := &animation{
		console: c,
		render:  render,
		stop:    make(chan struct{}),
		stopped: make(chan struct{}),
	}
	go a.run(interval)
	var once sync.Once
	return func() {
		once.Do(func() {
			close(a.stop)
			<-a.stopped
		})
	}
}

func (a *animation) run(interval time.Duration) {
	defer close(a.stopped)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	a.write(escapeHideCursor)
	defer a.write(escapeShowCursor)
	for frame := 0; ; frame++ {
		a.draw(a.render(frame))
		select {
		case <-a.stop:
			a.erase()
			return
		case <-ticker.C:
		}
	}
}

func (a *animation) write(s string) {
	a.console.mu.Lock()
	defer a.console.mu.Unlock()
	_, _ = fmt.Fprint(a.console.out, s)
}

// draw replaces the previously drawn block with lines. Lines are cut to the
// terminal width, because a wrapped line would break the cursor arithmetic.
func (a *animation) draw(lines []string) {
	width := a.console.width()
	var b strings.Builder
	b.WriteString(a.cursorToBlockStart())
	for i, line := range lines {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(escapeClearLine)
		b.WriteString(ansi.Truncate(line, width-1, "…"))
	}
	a.drawn = len(lines)
	a.write(b.String())
}

func (a *animation) erase() {
	if a.drawn == 0 {
		return
	}
	var b strings.Builder
	b.WriteString(a.cursorToBlockStart())
	for i := 0; i < a.drawn; i++ {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(escapeClearLine)
	}
	drawn := a.drawn
	a.drawn = 0
	b.WriteString(cursorUp(drawn - 1))
	b.WriteString("\r")
	a.write(b.String())
}

func (a *animation) cursorToBlockStart() string {
	if a.drawn == 0 {
		return "\r"
	}
	return cursorUp(a.drawn-1) + "\r"
}

func cursorUp(lines int) string {
	if lines <= 0 {
		return ""
	}
	return fmt.Sprintf("\x1b[%dA", lines)
}
