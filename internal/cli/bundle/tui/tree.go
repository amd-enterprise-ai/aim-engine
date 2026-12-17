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
	"path/filepath"
	"sort"
	"strings"

	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
)

// resourceNode is a row of the Resources tab: a directory, a YAML file with
// several resources, or a resource. A file with one resource is shown as that
// resource.
type resourceNode struct {
	depth int
	// path is the directory (with a trailing slash) or file, relative to the
	// bundle root.
	path string
	// name is the last element of path.
	name string
	// document is the index of the resource in bundleState.documents, or -1
	// for a directory or a file with several resources.
	document int
	// documents are the indexes of every resource under the node.
	documents []int
}

// buildTree lays the documents out as their directories and files.
func buildTree(documents []aimbundle.Document) []resourceNode {
	byPath := map[string][]int{}
	var paths []string
	for i, document := range documents {
		path := filepath.ToSlash(document.Path)
		if _, seen := byPath[path]; !seen {
			paths = append(paths, path)
		}
		byPath[path] = append(byPath[path], i)
	}
	sort.Strings(paths)
	under := func(prefix string) []int {
		var indexes []int
		for _, path := range paths {
			if strings.HasPrefix(path, prefix) {
				indexes = append(indexes, byPath[path]...)
			}
		}
		return indexes
	}

	var nodes []resourceNode
	var open []string
	for _, path := range paths {
		dirs := strings.Split(path, "/")
		file := dirs[len(dirs)-1]
		dirs = dirs[:len(dirs)-1]
		common := 0
		for common < len(open) && common < len(dirs) && open[common] == dirs[common] {
			common++
		}
		for depth := common; depth < len(dirs); depth++ {
			prefix := strings.Join(dirs[:depth+1], "/") + "/"
			nodes = append(nodes, resourceNode{depth: depth, path: prefix, name: dirs[depth] + "/", document: -1, documents: under(prefix)})
		}
		open = dirs

		indexes := byPath[path]
		if len(indexes) == 1 {
			nodes = append(nodes, resourceNode{depth: len(dirs), path: path, name: file, document: indexes[0], documents: indexes})
			continue
		}
		nodes = append(nodes, resourceNode{depth: len(dirs), path: path, name: file, document: -1, documents: indexes})
		for _, i := range indexes {
			nodes = append(nodes, resourceNode{depth: len(dirs) + 1, path: path, document: i, documents: []int{i}})
		}
	}
	return nodes
}

// documentKey identifies a resource across rereads of the bundle.
func documentKey(document aimbundle.Document) string {
	return document.Path + "\x00" + document.Ref()
}

// requiringResource returns the resource a model source's RequiredBy entry
// names, without the profile or model it adds in parentheses.
func requiringResource(requiredBy string) string {
	if i := strings.Index(requiredBy, " ("); i >= 0 {
		return requiredBy[:i]
	}
	return requiredBy
}

func (m *model) included(i int) bool {
	return !m.excluded[documentKey(m.bundle.documents[i])]
}

// filtered reports whether some resources are left out, so the actions act
// on part of the bundle.
func (m *model) filtered() bool {
	if m.bundle == nil {
		return false
	}
	for i := range m.bundle.documents {
		if !m.included(i) {
			return true
		}
	}
	return false
}

func (m *model) includedCount(indexes []int) int {
	count := 0
	for _, i := range indexes {
		if m.included(i) {
			count++
		}
	}
	return count
}

func (m *model) includedDocuments() []aimbundle.Document {
	var documents []aimbundle.Document
	for i, document := range m.bundle.documents {
		if m.included(i) {
			documents = append(documents, document)
		}
	}
	return documents
}

// sourceRows lists the model sources the included resources need: all of
// the bundle's when every resource is included, so the sources the lock file
// alone has show too.
func (m *model) sourceRows() []sourceRow {
	if m.bundle == nil {
		return nil
	}
	rows := m.bundle.sourceRows()
	if !m.filtered() {
		return rows
	}
	refs := map[string]bool{}
	for _, document := range m.includedDocuments() {
		refs[document.Ref()] = true
	}
	var visible []sourceRow
	for _, row := range rows {
		for _, requiredBy := range row.requiredBy() {
			if refs[requiringResource(requiredBy)] {
				visible = append(visible, row)
				break
			}
		}
	}
	return visible
}

// toggleIncluded leaves the resources under the cursor out when all of them
// are included, and includes them otherwise.
func (m *model) toggleIncluded() {
	nodes := m.bundle.nodes
	if len(nodes) == 0 {
		return
	}
	node := nodes[m.cursor[tabResources]]
	leaveOut := m.includedCount(node.documents) == len(node.documents)
	for _, i := range node.documents {
		key := documentKey(m.bundle.documents[i])
		if leaveOut {
			m.excluded[key] = true
		} else {
			delete(m.excluded, key)
		}
	}
	m.pruneSelection()
	m.clampCursors()
	m.moveCursor(1)
}

func (m *model) toggleAllIncluded() {
	if m.filtered() {
		m.excluded = map[string]bool{}
	} else {
		for _, document := range m.bundle.documents {
			m.excluded[documentKey(document)] = true
		}
	}
	m.pruneSelection()
	m.clampCursors()
}
