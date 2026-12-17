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

// Package bundle prepares model weights for a cluster that cannot download
// them, and loads them into it.
//
// A bundle is a directory of AIM resource YAMLs (AIMClusterModelSource,
// AIM(Cluster)Model, AIM(Cluster)ProfileSet, AIM(Cluster)Profile, ...). On a
// machine with network access the YAMLs are resolved into the model sources
// they need, pinned in a lock file, and downloaded under weights/. The
// directory is then carried to the air-gapped side, where the YAMLs are applied
// and each model source is sideloaded as an AIMArtifact the AIMProfileCaches
// adopt.
//
// Model sources are resolved with the controller's own functions, and files
// are selected with the downloader's filter semantics, so a bundle holds
// exactly what the controller would have downloaded.
package bundle

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
)

const (
	// LockFileName is the lock file at the root of a bundle.
	LockFileName = "aim-bundle.lock.yaml"
)

// Document is one resource read from a bundle's YAML files.
type Document struct {
	// Path is the file the document is in, relative to the bundle root.
	Path   string
	Object *unstructured.Unstructured
}

// Ref names the document's resource, e.g. "AIMModel team-a/qwen3".
func (d Document) Ref() string {
	name := d.Object.GetName()
	if ns := d.Object.GetNamespace(); ns != "" {
		name = ns + "/" + name
	}
	return d.Object.GetKind() + " " + name
}

// LoadDocuments reads every resource in the YAML files of the bundle's
// directory, skipping its cache, the lock file and hidden directories. Model
// repositories hold YAML files too, so a cache inside the directory must not
// be read. Multi-document files and kind: List are expanded.
func LoadDocuments(bundle Bundle) ([]Document, error) {
	root := bundle.Dir
	var documents []Document
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, _ := filepath.Rel(root, path)
		if entry.IsDir() {
			if path != root && (strings.HasPrefix(entry.Name(), ".") || sameDirectory(path, bundle.Cache.Root)) {
				return filepath.SkipDir
			}
			return nil
		}
		extension := strings.ToLower(filepath.Ext(path))
		if (extension != ".yaml" && extension != ".yml") || entry.Name() == LockFileName {
			return nil
		}
		found, err := readDocuments(path, relative)
		if err != nil {
			return err
		}
		documents = append(documents, found...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return documents, nil
}

func readDocuments(path, relative string) ([]Document, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	var documents []Document
	decoder := utilyaml.NewYAMLOrJSONDecoder(file, 4096)
	for index := 1; ; index++ {
		var content map[string]any
		if err := decoder.Decode(&content); err != nil {
			if errors.Is(err, io.EOF) {
				return documents, nil
			}
			return nil, fmt.Errorf("%s: document %d: %w", relative, index, err)
		}
		if len(content) == 0 {
			continue
		}
		object := &unstructured.Unstructured{Object: content}
		if object.GetAPIVersion() == "" || object.GetKind() == "" {
			return nil, fmt.Errorf("%s: document %d has no apiVersion or kind", relative, index)
		}
		if object.IsList() {
			list, err := object.ToList()
			if err != nil {
				return nil, fmt.Errorf("%s: document %d: %w", relative, index, err)
			}
			for i := range list.Items {
				documents = append(documents, Document{Path: relative, Object: &list.Items[i]})
			}
			continue
		}
		documents = append(documents, Document{Path: relative, Object: object})
	}
}
