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
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"golang.org/x/term"
)

// Styles use the 16 basic ANSI colors so they follow the user's terminal theme.
var (
	accentStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	successStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	warningStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	errorStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	mutedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	boldStyle    = lipgloss.NewStyle().Bold(true)
	headingStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6"))
)

const (
	symbolSuccess = "✓"
	symbolFailure = "✗"
	symbolWarning = "!"
	symbolPending = "•"
)

// Console writes the human-readable output of a command to stderr, keeping
// stdout free for output other programs consume. On a terminal it animates
// spinners and progress bars; elsewhere, such as in CI logs, it prints one
// plain line per event.
type Console struct {
	out         io.Writer
	file        *os.File
	screen      Screen
	interactive bool

	// mu serializes writes, so an animation never interleaves with a line.
	mu sync.Mutex
}

// Screen shows a console's output in a program that owns the terminal, such
// as a pane of a full-screen interface, instead of on the terminal directly.
// Its methods are called from the goroutine running a command.
type Screen interface {
	// Println adds a finished line.
	Println(line string)
	// SetLive shows the lines render returns below the finished lines, redrawn
	// as often as the screen likes, until SetLive(nil) removes them.
	SetLive(render func(frame int) []string)
	// Width is the width the lines should fit in.
	Width() int
}

// NewScreenConsole returns a console that shows its output on screen, with
// the same spinners and progress bars as on a terminal.
func NewScreenConsole(screen Screen) *Console {
	return &Console{out: io.Discard, screen: screen, interactive: true}
}

// NewConsole returns a console writing to file. Colors are downsampled to what
// the terminal supports and dropped when NO_COLOR is set or file is not a
// terminal.
func NewConsole(file *os.File) *Console {
	return &Console{
		out:         colorprofile.NewWriter(file, os.Environ()),
		file:        file,
		interactive: isInteractiveTerminal(file),
	}
}

func isInteractiveTerminal(file *os.File) bool {
	if !term.IsTerminal(int(file.Fd())) {
		return false
	}
	return os.Getenv("TERM") != "dumb" && os.Getenv("CI") == ""
}

// width returns the terminal width, or a conservative default when unknown.
func (c *Console) width() int {
	if c.screen != nil {
		return c.screen.Width()
	}
	if width, _, err := term.GetSize(int(c.file.Fd())); err == nil && width > 0 {
		return width
	}
	return 80
}

// println writes text, which may span several lines, followed by a newline.
func (c *Console) println(text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.screen != nil {
		for line := range strings.SplitSeq(text, "\n") {
			c.screen.Println(line)
		}
		return
	}
	_, _ = fmt.Fprintln(c.out, text)
}

// Heading starts a titled section, for commands that run several phases.
func (c *Console) Heading(title string) {
	c.println("\n" + headingStyle.Render(title))
}

// Success reports a completed action.
func (c *Console) Success(format string, args ...any) {
	c.println(successStyle.Render(symbolSuccess) + " " + fmt.Sprintf(format, args...))
}

// Warn reports something the user should know about but that did not stop
// the command.
func (c *Console) Warn(format string, args ...any) {
	c.println(warningStyle.Render(symbolWarning) + " " + fmt.Sprintf(format, args...))
}

// Error reports the error that ended the command, unless a step already
// reported it.
func (c *Console) Error(err error) {
	var reported reportedError
	if errors.As(err, &reported) {
		return
	}
	c.println(errorStyle.Render(symbolFailure + " " + err.Error()))
}

// Hint prints follow-up guidance, such as the next command to run.
func (c *Console) Hint(lines ...string) {
	for _, line := range lines {
		c.println("  " + mutedStyle.Render(line))
	}
}

// Command highlights a command line inside hint text.
func Command(command string) string {
	return accentStyle.Render(command)
}

// Bold emphasizes a value such as a resource name.
func Bold(text string) string {
	return boldStyle.Render(text)
}

// Muted de-emphasizes secondary detail.
func Muted(text string) string {
	return mutedStyle.Render(text)
}

// SuccessText styles text as a good outcome.
func SuccessText(text string) string {
	return successStyle.Render(text)
}

// WarnText styles text as needing attention.
func WarnText(text string) string {
	return warningStyle.Render(text)
}

// Fields prints aligned name and value pairs after a blank line, for a summary
// at the end of a command.
func (c *Console) Fields(pairs ...[2]string) {
	nameWidth := 0
	for _, pair := range pairs {
		nameWidth = max(nameWidth, lipgloss.Width(pair[0]))
	}
	lines := []string{""}
	for _, pair := range pairs {
		name := mutedStyle.Width(nameWidth).Render(pair[0])
		lines = append(lines, fmt.Sprintf("  %s  %s", name, pair[1]))
	}
	c.println(strings.Join(lines, "\n"))
}

// reportedError marks an error the console has already shown, so the command
// does not print it a second time when it returns.
type reportedError struct {
	error
}

func (e reportedError) Unwrap() error {
	return e.error
}
