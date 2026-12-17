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
	"archive/tar"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanDirectoryFollowsFileSymlinksAndSortsByPath(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "tokenizer.json"), "tok")
	writeFile(t, filepath.Join(root, "nested", "config.json"), "config")
	blob := filepath.Join(t.TempDir(), "blob")
	writeFile(t, blob, "weights!")
	if err := os.Symlink(blob, filepath.Join(root, "model.safetensors")); err != nil {
		t.Fatal(err)
	}

	directory, err := ScanDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, file := range directory.Files {
		paths = append(paths, file.Path)
	}
	if want := []string{"model.safetensors", "nested/config.json", "tokenizer.json"}; !reflect.DeepEqual(paths, want) {
		t.Errorf("paths = %v, want %v", paths, want)
	}
	if directory.TotalBytes != int64(len("tok")+len("config")+len("weights!")) {
		t.Errorf("total = %d", directory.TotalBytes)
	}
}

func TestScanDirectoryRejectsEmptyDirectory(t *testing.T) {
	if _, err := ScanDirectory(t.TempDir()); err == nil {
		t.Fatal("expected an error for a directory without files")
	}
}

// tarReceiver stands in for tar in the upload pod: it unpacks the stream it
// receives into memory.
type tarReceiver struct {
	files map[string]string
}

func (r *tarReceiver) Exec(_ context.Context, _, _, _ string, command []string, stdin io.Reader, _, _ io.Writer) error {
	if command[0] != "tar" {
		return errors.New("unexpected command " + strings.Join(command, " "))
	}
	r.files = map[string]string{}
	archive := tar.NewReader(stdin)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		content, err := io.ReadAll(archive)
		if err != nil {
			return err
		}
		r.files[header.Name] = string(content)
	}
}

type recordedProgress struct {
	files []string
	bytes int64
}

func (p *recordedProgress) StartFile(_ int, path string) { p.files = append(p.files, path) }
func (p *recordedProgress) Add(bytes int64)              { p.bytes += bytes }

func TestUploadFilesStreamsEveryFileAndReportsProgress(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "config.json"), `{"a":1}`)
	writeFile(t, filepath.Join(root, "sub", "weights.bin"), strings.Repeat("w", 100_000))
	directory, err := ScanDirectory(root)
	if err != nil {
		t.Fatal(err)
	}

	receiver := &tarReceiver{}
	progress := &recordedProgress{}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "upload", Namespace: "models"}}
	if err := UploadFiles(context.Background(), receiver, pod, directory, progress); err != nil {
		t.Fatal(err)
	}

	if receiver.files["config.json"] != `{"a":1}` || len(receiver.files["sub/weights.bin"]) != 100_000 {
		t.Errorf("received files = %v", keys(receiver.files))
	}
	if progress.bytes != directory.TotalBytes {
		t.Errorf("progress counted %d bytes, want %d", progress.bytes, directory.TotalBytes)
	}
	if want := []string{"config.json", "sub/weights.bin"}; !reflect.DeepEqual(progress.files, want) {
		t.Errorf("progress files = %v, want %v", progress.files, want)
	}
}

func keys(m map[string]string) []string {
	var out []string
	for key := range m {
		out = append(out, key)
	}
	return out
}

func TestParseRemoteFileList(t *testing.T) {
	files, err := parseRemoteFileList(strings.NewReader("7 ./config.json\n100000 ./sub/weights bin\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int64{"config.json": 7, "sub/weights bin": 100000}; !reflect.DeepEqual(files, want) {
		t.Errorf("files = %v, want %v", files, want)
	}
	if _, err := parseRemoteFileList(strings.NewReader("not-a-size ./x")); err == nil {
		t.Error("expected an error for a malformed line")
	}
}

func TestCompareFilesReportsMissingAndResizedFiles(t *testing.T) {
	directory := &LocalDirectory{Files: []LocalFile{
		{Path: "a", Size: 1},
		{Path: "b", Size: 2},
		{Path: "c", Size: 3},
	}}
	mismatches := CompareFiles(directory, map[string]int64{"a": 1, "c": 30, "extra": 5})
	want := []FileMismatch{
		{Path: "b", LocalSize: 2, Missing: true},
		{Path: "c", LocalSize: 3, RemoteSize: 30},
	}
	if !reflect.DeepEqual(mismatches, want) {
		t.Errorf("mismatches = %+v, want %+v", mismatches, want)
	}
}
