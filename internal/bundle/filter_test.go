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

package bundle

import (
	"regexp"
	"slices"
	"testing"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
)

// The expected results are Python's fnmatch.fnmatch(name, glob), which every
// downloader script uses.
func TestTranslateGlobMatchesPythonFnmatch(t *testing.T) {
	cases := []struct {
		glob, name string
		want       bool
	}{
		{"*/*", "original/model.bin", true},
		{"*/*", "config.json", false},
		{"*/*", "a/b/c.bin", true},
		{"*.safetensors", "model.safetensors", true},
		{"*.safetensors", "sub/model.safetensors", true},
		{"original/*", "original/x/y.bin", true},
		{"model-?.bin", "model-1.bin", true},
		{"model-?.bin", "model-12.bin", false},
		{"[ab]*.json", "a.json", true},
		{"[!ab]*.json", "a.json", false},
		{"[!ab]*.json", "c.json", true},
		{"*.JSON", "config.json", false},
		{"config.json", "config.json", true},
		{"[a-c]?.txt", "b1.txt", true},
		{"weird[.txt", "weird[.txt", true},
		{"a.b", "aXb", false},
		{"**/*.bin", "x.bin", false},
		{"**/*.bin", "d/x.bin", true},
		{"*", "dir/file", true},
		{"[]]x", "]x", true},
		{"[!]]x", "ax", true},
		{`\*`, `\x`, true},
	}
	for _, tc := range cases {
		got := regexp.MustCompile(translateGlob(tc.glob)).MatchString(tc.name)
		if got != tc.want {
			t.Errorf("fnmatch(%q, %q) = %v, want %v", tc.name, tc.glob, got, tc.want)
		}
	}
}

func TestSelectFilesAppliesIncludeThenExclude(t *testing.T) {
	paths := []string{"config.json", "model.safetensors", "original/consolidated.pth", "vae/x.bin", "README.md"}

	got := SelectFiles(paths, &aimv1alpha1.AIMDownloadFilter{Exclude: []string{"*/*"}})
	if want := []string{"config.json", "model.safetensors", "README.md"}; !slices.Equal(got, want) {
		t.Errorf("exclude */* = %v, want %v", got, want)
	}

	got = SelectFiles(paths, &aimv1alpha1.AIMDownloadFilter{Include: []string{"*.json", "vae/"}, Exclude: []string{"config*"}})
	if want := []string{"vae/x.bin"}; !slices.Equal(got, want) {
		t.Errorf("include *.json,vae/ exclude config* = %v, want %v", got, want)
	}

	if got := SelectFiles(paths, nil); !slices.Equal(got, paths) {
		t.Errorf("nil filter = %v, want every path", got)
	}
}
