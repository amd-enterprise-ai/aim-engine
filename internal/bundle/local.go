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
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/amd-enterprise-ai/aim-engine/internal/sideload"
)

// SourceStatus is how much of a source is in the bundle. It compares sizes
// only; Verify checks the content.
type SourceStatus struct {
	Source       LockedSource
	PresentFiles int
	PresentBytes int64
	// PartialBytes have been downloaded into files that are not complete yet.
	PartialBytes int64
}

// Complete reports whether every file of the source is in the bundle.
func (s SourceStatus) Complete() bool {
	return s.PresentFiles == len(s.Source.Files)
}

// MissingBytes is how much is left to download.
func (s SourceStatus) MissingBytes() int64 {
	return s.Source.TotalBytes - s.PresentBytes - s.PartialBytes
}

// Status reports how much of source is in the store.
func Status(store Store, source LockedSource) SourceStatus {
	status := SourceStatus{Source: source}
	for _, file := range source.Files {
		local := store.BlobPath(source, file)
		if info, err := os.Stat(local); err == nil && info.Size() == file.Size {
			status.PresentFiles++
			status.PresentBytes += file.Size
			continue
		}
		if info, err := os.Stat(local + ".incomplete"); err == nil && info.Size() <= file.Size {
			status.PartialBytes += info.Size()
		}
	}
	return status
}

// LocalDirectory describes the files of a complete source for an upload. It
// reads the blobs, not the snapshot links, so a copy of the store that lost
// its links still uploads.
func LocalDirectory(store Store, source LockedSource) (*sideload.LocalDirectory, error) {
	status := Status(store, source)
	if !status.Complete() {
		return nil, fmt.Errorf("%s is incomplete in the bundle: %d of %d files", source.Name(), status.PresentFiles, len(source.Files))
	}
	directory := &sideload.LocalDirectory{Root: store.SnapshotDir(source)}
	for _, file := range source.Files {
		directory.Files = append(directory.Files, sideload.LocalFile{
			Path:       file.Path,
			SourcePath: store.BlobPath(source, file),
			Size:       file.Size,
		})
		directory.TotalBytes += file.Size
	}
	return directory, nil
}

// Downloader downloads one file of a repository.
type Downloader interface {
	Download(ctx context.Context, repo, revision string, file LockedFile, dest string, progress func(int64)) error
}

// FileProgress follows a transfer of many files, some of them in parallel.
type FileProgress interface {
	Add(n int64)
	FileStarted(name string)
	FileFinished(name string)
}

// FetchPlan is what Fetch downloads.
type FetchPlan struct {
	Items []FetchItem
	// Bytes is what is left to download, not counting partial downloads.
	Bytes int64
}

// FetchItem is one file to download.
type FetchItem struct {
	Source LockedSource
	File   LockedFile
}

// PlanFetch lists the files of sources missing from the store. Files with
// the same content in the same repository are downloaded once.
func PlanFetch(store Store, sources []LockedSource) FetchPlan {
	var plan FetchPlan
	seen := map[string]bool{}
	for _, source := range sources {
		for _, file := range source.Files {
			local := store.BlobPath(source, file)
			if seen[local] {
				continue
			}
			seen[local] = true
			if info, err := os.Stat(local); err == nil && info.Size() == file.Size {
				continue
			}
			plan.Items = append(plan.Items, FetchItem{Source: source, File: file})
			plan.Bytes += file.Size
			if info, err := os.Stat(local + ".incomplete"); err == nil && info.Size() <= file.Size {
				plan.Bytes -= info.Size()
			}
		}
	}
	return plan
}

// FetchResult is what Fetch did.
type FetchResult struct {
	// Reused counts the files taken from another hub cache instead of
	// downloaded, and ReusedBytes their size.
	Reused      int
	ReusedBytes int64
}

// Fetch puts the plan's files into the store, parallel at a time. A file the
// hub cache reuseFrom has with the same checksum is taken from there;
// the others are downloaded. A file that fails does not stop the others; the
// errors are returned together.
func Fetch(ctx context.Context, store Store, plan FetchPlan, downloader Downloader, reuseFrom string, parallel int, progress FileProgress) (FetchResult, error) {
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(max(1, parallel))
	var mu sync.Mutex
	var failures []error
	var result FetchResult
	for _, item := range plan.Items {
		group.Go(func() error {
			ctx := groupCtx
			if ctx.Err() != nil {
				return nil
			}
			local := store.BlobPath(item.Source, item.File)
			// A blob of the wrong size was cut short or corrupted.
			if info, err := os.Stat(local); err == nil && info.Size() != item.File.Size {
				if err := os.Remove(local); err != nil {
					return err
				}
			}
			if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
				return err
			}
			progress.FileStarted(item.File.Path)
			defer progress.FileFinished(item.File.Path)
			reused, err := store.reuseBlob(ctx, reuseFrom, item.Source, item.File, progress.Add)
			if reused {
				mu.Lock()
				result.Reused++
				result.ReusedBytes += item.File.Size
				mu.Unlock()
				return nil
			}
			if err == nil {
				err = downloader.Download(ctx, repositoryOf(item.Source), item.Source.Revision, item.File, local, progress.Add)
			}
			if err != nil && ctx.Err() == nil {
				mu.Lock()
				failures = append(failures, fmt.Errorf("%s: %w", item.Source.Name(), err))
				mu.Unlock()
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return result, err
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	return result, errors.Join(failures...)
}

// Mismatch is a file whose content in the bundle differs from the lock.
type Mismatch struct {
	Source string
	Path   string
	Reason string
}

func (m Mismatch) String() string {
	return m.Source + ": " + m.Path + ": " + m.Reason
}

// VerifyBytes is how much Verify reads for sources: the size of their files.
func VerifyBytes(sources []LockedSource) int64 {
	var total int64
	for _, source := range sources {
		total += source.TotalBytes
	}
	return total
}

// Verify checks every file of sources in the store against the checksums in
// the lock.
func Verify(ctx context.Context, store Store, sources []LockedSource, parallel int, progress FileProgress) ([]Mismatch, error) {
	group, ctx := errgroup.WithContext(ctx)
	group.SetLimit(max(1, parallel))
	var mu sync.Mutex
	var mismatches []Mismatch
	for _, source := range sources {
		for _, file := range source.Files {
			group.Go(func() error {
				progress.FileStarted(file.Path)
				defer progress.FileFinished(file.Path)
				reason, err := verifyFile(ctx, store.BlobPath(source, file), file, progress.Add)
				if err != nil {
					return err
				}
				if reason != "" {
					mu.Lock()
					mismatches = append(mismatches, Mismatch{Source: source.Name(), Path: file.Path, Reason: reason})
					mu.Unlock()
				}
				return nil
			})
		}
	}
	err := group.Wait()
	return mismatches, err
}

func verifyFile(ctx context.Context, path string, file LockedFile, progress func(int64)) (string, error) {
	input, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		progress(file.Size)
		return "missing", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = input.Close() }()
	info, err := input.Stat()
	if err != nil {
		return "", err
	}
	if info.Size() != file.Size {
		progress(file.Size)
		return fmt.Sprintf("size is %d, want %d", info.Size(), file.Size), nil
	}
	checksum := newFileChecksum(file)
	reader := &contextReader{ctx: ctx, reader: input, progress: progress}
	if _, err := io.Copy(checksum, reader); err != nil {
		return "", err
	}
	if err := checksum.verify(); err != nil {
		return err.Error(), nil
	}
	return "", nil
}

type contextReader struct {
	ctx      context.Context
	reader   io.Reader
	progress func(int64)
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if n > 0 {
		r.progress(int64(n))
	}
	return n, err
}
