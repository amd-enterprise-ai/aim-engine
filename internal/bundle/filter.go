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
	"strings"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimartifact"
)

// SelectFiles returns the paths a downloader keeps under filter, in their
// original order. It renders the globs with aimartifact.DownloaderGlobs and
// matches them as Python's fnmatch does, like every downloader script, so the
// bundle holds exactly the files a download Job would have written.
func SelectFiles(paths []string, filter *aimv1alpha1.AIMDownloadFilter) []string {
	if filter == nil {
		return paths
	}
	include := compileGlobs(filter.Include)
	exclude := compileGlobs(filter.Exclude)
	var selected []string
	for _, path := range paths {
		if len(include) > 0 && !matchesAny(include, path) {
			continue
		}
		if matchesAny(exclude, path) {
			continue
		}
		selected = append(selected, path)
	}
	return selected
}

func compileGlobs(globs []string) []*regexp.Regexp {
	rendered := aimartifact.DownloaderGlobs(globs)
	if rendered == "" {
		return nil
	}
	var compiled []*regexp.Regexp
	// The downloaders receive the globs comma-separated and split them the same way.
	for _, glob := range strings.Split(rendered, ",") {
		if re, err := regexp.Compile(translateGlob(glob)); err == nil {
			compiled = append(compiled, re)
		}
	}
	return compiled
}

func matchesAny(globs []*regexp.Regexp, path string) bool {
	for _, re := range globs {
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

// translateGlob converts an fnmatch pattern to a regular expression the way
// Python's fnmatch.translate does: "*" and "?" also match "/", "[...]" is a
// character set with "!" for negation, and an unclosed "[" is a literal.
func translateGlob(glob string) string {
	var out strings.Builder
	out.WriteString(`(?s)^`)
	for i := 0; i < len(glob); {
		c := glob[i]
		i++
		switch c {
		case '*':
			for i < len(glob) && glob[i] == '*' {
				i++
			}
			out.WriteString(`.*`)
		case '?':
			out.WriteString(`.`)
		case '[':
			end := i
			if end < len(glob) && glob[end] == '!' {
				end++
			}
			if end < len(glob) && glob[end] == ']' {
				end++
			}
			for end < len(glob) && glob[end] != ']' {
				end++
			}
			if end >= len(glob) {
				out.WriteString(`\[`)
				continue
			}
			out.WriteString(translateSet(glob[i:end]))
			i = end + 1
		default:
			out.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	out.WriteString(`$`)
	return out.String()
}

func translateSet(set string) string {
	var out strings.Builder
	out.WriteByte('[')
	if strings.HasPrefix(set, "!") {
		out.WriteByte('^')
		set = set[1:]
	}
	for i := 0; i < len(set); i++ {
		switch c := set[i]; c {
		case '\\', '^', '[', ']':
			out.WriteByte('\\')
			out.WriteByte(c)
		default:
			out.WriteByte(c)
		}
	}
	out.WriteByte(']')
	return out.String()
}
