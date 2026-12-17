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
	"crypto/sha1" //nolint:gosec // git blob IDs are SHA-1
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
)

const bundleYAML = `
apiVersion: aim.eai.amd.com/v1alpha1
kind: AIMClusterModelSource
metadata:
  name: catalog
spec:
  models:
  - modelId: Qwen/Qwen3-0.6B
  - modelId: acme/custom
    source:
      uri: hf://acme/custom-weights
  images:
  - amdenterpriseai/aim-qwen-qwen3-32b:0.8.4
---
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMModel
metadata:
  name: qwen3
  namespace: team-a
spec:
  modelId: Qwen/Qwen3-0.6B
---
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMModel
metadata:
  name: llama
spec:
  image: docker.io/amdenterpriseai/aim-meta-llama:0.8.4
---
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMProfileSet
metadata:
  name: subset
spec:
  overrides:
    modelSources:
    - modelId: Qwen/Qwen3-0.6B
      sourceUri: hf://Qwen/Qwen3-0.6B
      downloadFilter:
        include: ["*.json"]
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: unrelated
`

func writeBundle(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestResolveFindsTheControllersModelSources(t *testing.T) {
	root := writeBundle(t, map[string]string{
		"models.yaml":                           bundleYAML,
		DefaultCacheDirName + "/meta/junk.yaml": "not: [valid",
		".git/junk.yaml":                        "not: [valid",
		"elsewhere/cache/junk.yaml":             "not: [valid",
		LockFileName:                            "apiVersion: x",
		"nested/" + LockFileName:                "apiVersion: aimctl.eai.amd.com/v1alpha1\nkind: BundleLock\n",
	})
	documents, err := LoadDocuments(Open(root, filepath.Join(root, "elsewhere", "cache")))
	if err != nil {
		t.Fatal(err)
	}
	if len(documents) != 5 {
		t.Fatalf("loaded %d documents, want 5 (hidden directories, the cache and lock files at any depth are skipped)", len(documents))
	}
	resolution, err := Resolve(context.Background(), documents, nil)
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, source := range resolution.Sources {
		got = append(got, fmt.Sprintf("%s %s filter=%v by=%d", source.ModelID, source.SourceURI, source.DownloadFilter != nil, len(source.RequiredBy)))
	}
	want := []string{
		"Qwen/Qwen3-0.6B hf://Qwen/Qwen3-0.6B filter=false by=2",
		"acme/custom hf://acme/custom-weights filter=false by=1",
		"Qwen/Qwen3-0.6B hf://Qwen/Qwen3-0.6B filter=true by=1",
	}
	if !slices.Equal(got, want) {
		t.Errorf("sources:\n got %q\nwant %q", got, want)
	}

	var unresolved []string
	for _, issue := range resolution.Unresolved {
		unresolved = append(unresolved, issue.Resource)
	}
	if want := []string{"AIMClusterModelSource catalog", "AIMModel llama"}; !slices.Equal(unresolved, want) {
		t.Errorf("unresolved = %q, want %q", unresolved, want)
	}
}

// fakeHub serves one repository the way the Hub API and resolve endpoint do.
type fakeHub struct {
	files    map[string][]byte
	revision string
	// failOnce makes the first request for each listed file drop after half the bytes.
	failOnce map[string]bool
	mu       sync.Mutex
	ranges   []string
	requests atomic.Int32
}

func (h *fakeHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.requests.Add(1)
	if strings.HasPrefix(r.URL.Path, "/api/models/") {
		type lfs struct {
			SHA256 string `json:"sha256"`
			Size   int64  `json:"size"`
		}
		type sibling struct {
			Path   string `json:"rfilename"`
			Size   int64  `json:"size"`
			BlobID string `json:"blobId"`
			LFS    *lfs   `json:"lfs,omitempty"`
		}
		info := struct {
			SHA      string    `json:"sha"`
			Siblings []sibling `json:"siblings"`
		}{SHA: h.revision}
		for name, content := range h.files {
			entry := sibling{Path: name, Size: int64(len(content))}
			if strings.HasSuffix(name, ".safetensors") {
				sum := sha256.Sum256(content)
				entry.LFS = &lfs{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(content))}
			} else {
				entry.BlobID = gitBlobSHA1(content)
			}
			info.Siblings = append(info.Siblings, entry)
		}
		slices.SortFunc(info.Siblings, func(a, b sibling) int { return strings.Compare(a.Path, b.Path) })
		_ = json.NewEncoder(w).Encode(info)
		return
	}
	prefix := "/org/model/resolve/" + h.revision + "/"
	name, ok := strings.CutPrefix(r.URL.Path, prefix)
	content, found := h.files[name]
	if !ok || !found {
		http.NotFound(w, r)
		return
	}
	h.mu.Lock()
	h.ranges = append(h.ranges, name+" "+r.Header.Get("Range"))
	fail := h.failOnce[name]
	delete(h.failOnce, name)
	h.mu.Unlock()

	start := 0
	if value, ok := strings.CutPrefix(r.Header.Get("Range"), "bytes="); ok {
		start, _ = strconv.Atoi(strings.TrimSuffix(value, "-"))
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(content)-1, len(content)))
		w.Header().Set("Content-Length", strconv.Itoa(len(content)-start))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	}
	body := content[start:]
	if fail {
		_, _ = w.Write(body[:len(body)/2])
		if hijacker, ok := w.(http.Hijacker); ok {
			conn, _, _ := hijacker.Hijack()
			_ = conn.Close()
		}
		return
	}
	_, _ = w.Write(body)
}

func gitBlobSHA1(content []byte) string {
	hash := sha1.New() //nolint:gosec // git blob IDs are SHA-1
	_, _ = fmt.Fprintf(hash, "blob %d\x00", len(content))
	hash.Write(content)
	return hex.EncodeToString(hash.Sum(nil))
}

type countingProgress struct {
	bytes    atomic.Int64
	finished atomic.Int32
}

func (p *countingProgress) Add(n int64)         { p.bytes.Add(n) }
func (p *countingProgress) FileStarted(string)  {}
func (p *countingProgress) FileFinished(string) { p.finished.Add(1) }

func TestLockFetchAndVerify(t *testing.T) {
	weights := []byte(strings.Repeat("weights!", 4096))
	hub := &fakeHub{
		revision: "abc123",
		files: map[string][]byte{
			"config.json":                 []byte(`{"model_type":"qwen3"}`),
			"model.safetensors":           weights,
			"original/consolidated.pth":   []byte("duplicate weights"),
			"tokenizer/tokenizer.model":   []byte("tokens"),
			"generation_config.json":      []byte(`{}`),
			"README.md":                   []byte("# model"),
			"onnx/model.onnx":             []byte("onnx"),
			"original/params.json":        []byte(`{"dim":1}`),
			"tokenizer/special_tokens.md": []byte("special"),
		},
		failOnce: map[string]bool{"model.safetensors": true},
	}
	server := httptest.NewServer(hub)
	defer server.Close()
	client := &Hub{Endpoint: server.URL, client: server.Client()}

	root := t.TempDir()
	store := Open(root, "").Cache
	resolution := &Resolution{Sources: []Source{
		{AIMModelSource: aimv1alpha1.AIMModelSource{ModelID: "org/model", SourceURI: "hf://org/model"}, RequiredBy: []string{"AIMModel a"}},
		{AIMModelSource: aimv1alpha1.AIMModelSource{
			ModelID: "org/model", SourceURI: "hf://org/model",
			DownloadFilter: &aimv1alpha1.AIMDownloadFilter{Include: []string{"*.json"}},
		}, RequiredBy: []string{"AIMModel b"}},
		{AIMModelSource: aimv1alpha1.AIMModelSource{ModelID: "s3/model", SourceURI: "s3://bucket/model"}, RequiredBy: []string{"AIMModel c"}},
	}}
	ctx := context.Background()
	lock, err := BuildLock(ctx, resolution, client, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(lock.Sources) != 2 || len(lock.Unresolved) != 1 {
		t.Fatalf("locked %d sources and %d unresolved, want 2 and 1 (s3 is not supported)", len(lock.Sources), len(lock.Unresolved))
	}

	whole, subset := lock.Sources[0], lock.Sources[1]
	var wholeFiles []string
	for _, file := range whole.Files {
		wholeFiles = append(wholeFiles, file.Path)
	}
	if want := []string{"README.md", "config.json", "generation_config.json", "model.safetensors"}; !slices.Equal(wholeFiles, want) {
		t.Errorf("files without a filter = %v, want the hf:// default (no subdirectories) %v", wholeFiles, want)
	}
	if whole.DownloadFilter != nil || whole.FileFilter == nil {
		t.Errorf("source without a filter: downloadFilter = %v, fileFilter = %v; want nil and the hf:// default", whole.DownloadFilter, whole.FileFilter)
	}
	if len(subset.Files) != 3 {
		t.Errorf("include *.json selected %d files, want 3 (fnmatch * crosses /)", len(subset.Files))
	}

	if err := WriteLock(root, lock); err != nil {
		t.Fatal(err)
	}
	reread, err := ReadLock(root)
	if err != nil {
		t.Fatal(err)
	}
	if reread.Sources[0].DownloadFilter != nil || reread.Sources[1].DownloadFilter == nil {
		t.Error("the lock file must keep a missing download filter distinct from a set one")
	}

	plan := PlanFetch(store, reread.Sources)
	if len(plan.Items) != 5 {
		t.Errorf("plan has %d files, want 5: files shared by both sources are downloaded once", len(plan.Items))
	}
	progress := &countingProgress{}
	if _, err := Fetch(ctx, store, plan, client, "", 2, progress); err != nil {
		t.Fatal(err)
	}
	for _, source := range reread.Sources {
		if status := Status(store, source); !status.Complete() {
			t.Errorf("%s is incomplete after fetch: %+v", source.SourceURI, status)
		}
	}
	if !slices.Contains(hub.ranges, fmt.Sprintf("model.safetensors bytes=%d-", len(weights)/2)) {
		t.Errorf("the dropped download was not resumed with a range request: %v", hub.ranges)
	}

	mismatches, err := Verify(ctx, store, reread.Sources, 2, &countingProgress{})
	if err != nil || len(mismatches) != 0 {
		t.Fatalf("verify after fetch: %v %v", mismatches, err)
	}
	corrupt := store.BlobPath(whole, fileNamed(t, whole, "config.json"))
	if err := os.WriteFile(corrupt, []byte(`{"model_type":"llama"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mismatches, err = Verify(ctx, store, []LockedSource{whole}, 2, &countingProgress{})
	if err != nil || len(mismatches) != 1 || mismatches[0].Path != "config.json" {
		t.Errorf("verify after corrupting config.json = %v %v, want one checksum mismatch", mismatches, err)
	}

	requests := hub.requests.Load()
	if again := PlanFetch(store, reread.Sources); len(again.Items) != 0 {
		t.Errorf("second plan has %d files, want none", len(again.Items))
	}
	if hub.requests.Load() != requests {
		t.Error("planning must not contact the Hub")
	}
}

func fileNamed(t *testing.T, source LockedSource, path string) LockedFile {
	t.Helper()
	for _, file := range source.Files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("%s has no file %s", source.SourceURI, path)
	return LockedFile{}
}

func TestBuildLockKeepsPinnedRevisions(t *testing.T) {
	var asked []string
	reader := repositoryReaderFunc(func(_ context.Context, _, revision string) (*Repository, error) {
		asked = append(asked, revision)
		return &Repository{Revision: revision, Files: []LockedFile{{Path: "config.json", Size: 2}}}, nil
	})
	resolution := &Resolution{Sources: []Source{{AIMModelSource: aimv1alpha1.AIMModelSource{SourceURI: "hf://org/model"}}}}
	previous := &Lock{Sources: []LockedSource{{SourceURI: "hf://org/model", Revision: "old"}}}

	if _, err := BuildLock(context.Background(), resolution, reader, previous, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildLock(context.Background(), resolution, reader, nil, nil); err != nil {
		t.Fatal(err)
	}
	if want := []string{"old", defaultRevision}; !slices.Equal(asked, want) {
		t.Errorf("revisions asked = %v, want %v", asked, want)
	}
}

type repositoryReaderFunc func(ctx context.Context, repo, revision string) (*Repository, error)

func (f repositoryReaderFunc) Repository(ctx context.Context, repo, revision string) (*Repository, error) {
	return f(ctx, repo, revision)
}

func TestPrepareForApplyRewritesImages(t *testing.T) {
	documents, err := LoadDocuments(Open(writeBundle(t, map[string]string{"models.yaml": bundleYAML + `
---
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMModel
metadata:
  name: bare
spec:
  image: busybox:1.36
`}), ""))
	if err != nil {
		t.Fatal(err)
	}
	rewrites := []RegistryRewrite{{From: "docker.io", To: "registry.internal:5000"}}

	byName := map[string]Document{}
	for _, document := range documents {
		byName[document.Object.GetName()] = document
	}

	source, changed := PrepareForApply(byName["catalog"], "team-a", false, rewrites)
	if registry := unstructuredString(source.Object, "spec", "registry"); registry != "registry.internal:5000" || changed != 1 {
		t.Errorf("AIMClusterModelSource registry = %q (%d changes), want the mirror; its images name no registry and use it", registry, changed)
	}
	if source.GetNamespace() != "" {
		t.Error("a cluster-scoped resource must get no namespace")
	}

	llama, _ := PrepareForApply(byName["llama"], "team-a", true, rewrites)
	if image := unstructuredString(llama.Object, "spec", "image"); image != "registry.internal:5000/amdenterpriseai/aim-meta-llama:0.8.4" {
		t.Errorf("image = %q", image)
	}
	if llama.GetNamespace() != "team-a" {
		t.Errorf("namespace = %q, want the default for a namespaced resource without one", llama.GetNamespace())
	}

	bare, _ := PrepareForApply(byName["bare"], "team-a", true, rewrites)
	if image := unstructuredString(bare.Object, "spec", "image"); image != "registry.internal:5000/library/busybox:1.36" {
		t.Errorf("image = %q, want Docker Hub's library/ prefix", image)
	}

	qwen, _ := PrepareForApply(byName["qwen3"], "team-b", true, rewrites)
	if qwen.GetNamespace() != "team-a" {
		t.Error("a resource that names its namespace keeps it")
	}
}

func unstructuredString(object map[string]any, fields ...string) string {
	var current any = object
	for _, field := range fields {
		next, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = next[field]
	}
	value, _ := current.(string)
	return value
}
