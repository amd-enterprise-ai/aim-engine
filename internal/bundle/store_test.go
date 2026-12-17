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
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/registry"
)

func TestCachedRepositoriesReadEachCommitOnce(t *testing.T) {
	commit := strings.Repeat("c", 40)
	var asked []string
	reader := repositoryReaderFunc(func(_ context.Context, _, revision string) (*Repository, error) {
		asked = append(asked, revision)
		return &Repository{Revision: commit, Files: []LockedFile{{Path: "config.json", Size: 2}}}, nil
	})
	store := Store{Root: t.TempDir()}
	ctx := context.Background()

	first := &CachedRepositories{Hub: reader, Store: store}
	for _, revision := range []string{"main", "main", commit} {
		repository, err := first.Repository(ctx, "org/model", revision)
		if err != nil {
			t.Fatal(err)
		}
		if repository.Revision != commit || len(repository.Files) != 1 {
			t.Errorf("%s resolved to %+v", revision, repository)
		}
	}
	later := &CachedRepositories{Hub: reader, Store: store}
	if _, err := later.Repository(ctx, "org/model", "main"); err != nil {
		t.Fatal(err)
	}
	updated := &CachedRepositories{Hub: reader, Store: store, Refresh: true}
	for _, revision := range []string{"main", commit} {
		if _, err := updated.Repository(ctx, "org/model", revision); err != nil {
			t.Fatal(err)
		}
	}

	if want := []string{"main", "main"}; !slices.Equal(asked, want) {
		t.Errorf("asked the Hub for %v, want %v: once, then again only to move the branch on --update", asked, want)
	}
	if first.Lookups != 1 || later.Lookups != 0 || updated.Lookups != 1 {
		t.Errorf("lookups = %d, %d, %d; want 1, 0, 1", first.Lookups, later.Lookups, updated.Lookups)
	}
}

// countingHandler counts the requests a registry received and the blobs it
// served.
type countingHandler struct {
	handler  http.Handler
	requests atomic.Int32
	blobs    atomic.Int32
}

func (c *countingHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.requests.Add(1)
	if strings.Contains(r.URL.Path, "/blobs/") && r.Method == http.MethodGet {
		c.blobs.Add(1)
	}
	c.handler.ServeHTTP(w, r)
}

func TestImageLookupCachesProfilesByDigest(t *testing.T) {
	counter := &countingHandler{handler: registry.New(registry.Logger(log.New(io.Discard, "", 0)))}
	server := httptest.NewServer(counter)
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	reference := pushImage(t, host, "aim-model", "COPY profiles /workspace/aim-runtime/profiles",
		layerOf(t, map[string]string{"opt/runtime.bin": "runtime"}),
		layerOf(t, map[string]string{profilesDirectory + "/org/model/fp8-latency.yaml": profileYAML("org/model")}))
	store := Store{Root: t.TempDir()}
	ctx := context.Background()

	read, err := (&ImageLookup{Store: store}).Image(ctx, reference)
	if err != nil {
		t.Fatal(err)
	}
	if len(read.Profiles) != 1 || counter.blobs.Load() == 0 {
		t.Fatalf("first lookup read %d profiles and %d blobs", len(read.Profiles), counter.blobs.Load())
	}

	requests, blobs := counter.requests.Load(), counter.blobs.Load()
	cached, err := (&ImageLookup{Store: store}).Image(ctx, reference)
	if err != nil || cached.Digest != read.Digest || len(cached.Profiles) != 1 {
		t.Fatalf("cached lookup = %+v, %v", cached, err)
	}
	if counter.requests.Load() != requests {
		t.Error("a cached image contacted the registry without --update")
	}
	offline, err := (&ImageLookup{Store: store, Offline: true}).Image(ctx, reference)
	if err != nil || offline.Digest != read.Digest {
		t.Errorf("offline lookup of a cached image = %+v, %v", offline, err)
	}

	if _, err := (&ImageLookup{Store: store, Refresh: true}).Image(ctx, reference); err != nil {
		t.Fatal(err)
	}
	if counter.requests.Load() == requests || counter.blobs.Load() != blobs {
		t.Errorf("--update made %d requests and read %d blobs; want the tag looked up again and no layers read for a known digest",
			counter.requests.Load()-requests, counter.blobs.Load()-blobs)
	}
}

// fakeDownloader serves files from memory and records which it downloaded.
type fakeDownloader struct {
	files      map[string][]byte
	mu         sync.Mutex
	downloaded []string
}

func (d *fakeDownloader) Download(_ context.Context, _, _ string, file LockedFile, dest string, progress func(int64)) error {
	d.mu.Lock()
	d.downloaded = append(d.downloaded, file.Path)
	d.mu.Unlock()
	progress(int64(len(d.files[file.Path])))
	return os.WriteFile(dest, d.files[file.Path], 0o644)
}

func lfsFile(path string, content []byte) LockedFile {
	sum := sha256.Sum256(content)
	return LockedFile{Path: path, Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}
}

func TestFetchTakesFilesFromAHuggingFaceCacheAndLinksSnapshots(t *testing.T) {
	contents := map[string][]byte{
		"model.safetensors":   []byte("the weights"),
		"tokenizer/vocab.bin": []byte("the vocabulary"),
		"config.json":         []byte(`{"layers":2}`),
	}
	source := LockedSource{SourceURI: "hf://org/model", Revision: strings.Repeat("a", 40)}
	for _, path := range []string{"config.json", "model.safetensors", "tokenizer/vocab.bin"} {
		source.Files = append(source.Files, lfsFile(path, contents[path]))
	}

	// The machine's Hugging Face cache has the weights, and a corrupted
	// vocabulary of the right size.
	other := t.TempDir()
	blobs := filepath.Join(hubRepositoryDir(other, "org/model"), "blobs")
	if err := os.MkdirAll(blobs, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string][]byte{"model.safetensors": contents["model.safetensors"], "tokenizer/vocab.bin": []byte("the vocabularY")} {
		if err := os.WriteFile(filepath.Join(blobs, blobName(fileNamed(t, source, path))), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	store := Open(t.TempDir(), "").Cache
	downloader := &fakeDownloader{files: contents}
	result, err := Fetch(context.Background(), store, PlanFetch(store, []LockedSource{source}), downloader, other, 2, &countingProgress{})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(downloader.downloaded)
	if want := []string{"config.json", "tokenizer/vocab.bin"}; !slices.Equal(downloader.downloaded, want) {
		t.Errorf("downloaded %v, want %v: the weights come from the other cache, the corrupted vocabulary does not", downloader.downloaded, want)
	}
	if result.Reused != 1 || result.ReusedBytes != int64(len(contents["model.safetensors"])) {
		t.Errorf("result = %+v, want the weights reused", result)
	}

	if err := store.LinkSnapshot(source); err != nil {
		t.Fatal(err)
	}
	for path, content := range contents {
		link := filepath.Join(store.SnapshotDir(source), filepath.FromSlash(path))
		target, err := os.Readlink(link)
		if err != nil || filepath.IsAbs(target) {
			t.Errorf("%s: link to %q, %v; want a relative link", path, target, err)
			continue
		}
		if got, err := os.ReadFile(link); err != nil || string(got) != string(content) {
			t.Errorf("%s through its snapshot = %q, %v", path, got, err)
		}
	}
	if ref, err := os.ReadFile(filepath.Join(store.RepositoryDir(source), "refs", "main")); err != nil || string(ref) != source.Revision {
		t.Errorf("refs/main = %q, %v; want the pinned revision", ref, err)
	}
	if status := Status(store, source); !status.Complete() {
		t.Errorf("status after fetch = %+v", status)
	}
}
