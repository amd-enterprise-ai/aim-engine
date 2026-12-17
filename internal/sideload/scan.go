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

package sideload

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// LocalFile is a file to upload.
type LocalFile struct {
	// Path is the file's path relative to the directory being uploaded, with
	// forward slashes. It is the file's path in the cache PVC.
	Path string
	// SourcePath is where the file is read from. For a symlink, as in a
	// HuggingFace cache snapshot, it is the link; reading follows it.
	SourcePath string
	Size       int64
}

// LocalDirectory is the content of a directory to upload.
type LocalDirectory struct {
	Root       string
	Files      []LocalFile
	TotalBytes int64
}

// ScanDirectory lists the regular files under root, following symlinks to
// files, sorted by path.
func ScanDirectory(root string) (*LocalDirectory, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}

	directory := &LocalDirectory{Root: root}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file or a symlink to one", path)
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		directory.Files = append(directory.Files, LocalFile{
			Path:       filepath.ToSlash(relative),
			SourcePath: path,
			Size:       info.Size(),
		})
		directory.TotalBytes += info.Size()
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(directory.Files) == 0 {
		return nil, fmt.Errorf("%s contains no files", root)
	}
	sort.Slice(directory.Files, func(i, j int) bool {
		return directory.Files[i].Path < directory.Files[j].Path
	})
	return directory, nil
}
