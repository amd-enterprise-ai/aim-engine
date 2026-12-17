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
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
)

func TestTransferRenderShowsBarBytesRateAndFile(t *testing.T) {
	notATerminal, err := os.CreateTemp(t.TempDir(), "console")
	if err != nil {
		t.Fatal(err)
	}
	console := &Console{out: &bytes.Buffer{}, file: notATerminal, interactive: true}
	transfer := &Transfer{console: console, title: "Uploading", totalBytes: 4 << 20, totalFiles: 2}
	transfer.bar.SetWidth(20)

	start := time.Now()
	transfer.samples = []rateSample{{at: start.Add(-2 * time.Second), bytes: 0}}
	transfer.StartFile(1, "model.safetensors")
	transfer.copiedBytes = 2 << 20

	lines := transfer.render(0)
	if len(lines) != 2 {
		t.Fatalf("rendered %d lines, want 2", len(lines))
	}
	header, status := ansi.Strip(lines[0]), ansi.Strip(lines[1])
	if !strings.Contains(header, "Uploading") || !strings.Contains(header, "50%") {
		t.Errorf("header = %q", header)
	}
	for _, want := range []string{"2.0 MiB / 4.0 MiB", "MiB/s", "left", "file 2/2", "model.safetensors"} {
		if !strings.Contains(status, want) {
			t.Errorf("status %q does not contain %q", status, want)
		}
	}
}
