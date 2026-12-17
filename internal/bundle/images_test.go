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
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
)

// profileYAML is a profile as AIM images ship it.
func profileYAML(modelID string, include ...string) string {
	profile := fmt.Sprintf(`aim_id: org/model
model_id: %s
metadata:
  engine: vllm
  accelerator_type: gpu
  accelerator_model: MI300X
  accelerator_count: 1
  metric: latency
  precision: fp8
  type: optimized
engine_args:
  tensor-parallel-size: 1
`, modelID)
	if len(include) > 0 {
		profile += "download_filter:\n  include:\n"
		for _, pattern := range include {
			profile += fmt.Sprintf("  - %q\n", pattern)
		}
	}
	return profile
}

func layerOf(t *testing.T, files map[string]string) v1.Layer {
	t.Helper()
	names := make([]string, 0, len(files))
	for file := range files {
		names = append(names, file)
	}
	sort.Strings(names)
	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for _, file := range names {
		if err := writer.WriteHeader(&tar.Header{Name: file, Mode: 0o644, Size: int64(len(files[file])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(files[file])); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	layer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(buffer.Bytes())), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return layer
}

func TestReadLayersStacksLayersAndHonoursWhiteouts(t *testing.T) {
	const profiles = profilesDirectory + "/"
	layers := []v1.Layer{
		layerOf(t, map[string]string{
			profiles + "org/model/a.yaml":      "lower a",
			profiles + "org/model/b.yaml":      "lower b",
			profiles + "general/g.yaml":        "lower g",
			profiles + "other/x.yaml":          "another model",
			profiles + "org/model/notes.txt":   "not a profile",
			"workspace/elsewhere/c.yaml":       "outside the profiles",
			profiles + "org/model/deep/d.yaml": "nested",
		}),
		layerOf(t, map[string]string{
			profiles + "org/model/a.yaml":     "upper a",
			profiles + "org/model/.wh.b.yaml": "",
			profiles + "general/.wh..wh..opq": "",
			profiles + "general/h.yaml":       "upper h",
		}),
	}
	files, err := readLayers(context.Background(), "test", layers, []int{0, 1}, profileMatcher("org/model"), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for file, content := range files {
		got[file] = string(content)
	}
	want := map[string]string{
		"org/model/a.yaml":      "upper a",
		"org/model/deep/d.yaml": "nested",
		"general/h.yaml":        "upper h",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// blobRecorder records which blobs a registry served.
type blobRecorder struct {
	handler http.Handler
	mu      sync.Mutex
	blobs   []string
}

func (b *blobRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, digest, ok := strings.Cut(r.URL.Path, "/blobs/"); ok && r.Method == http.MethodGet {
		b.mu.Lock()
		b.blobs = append(b.blobs, digest)
		b.mu.Unlock()
	}
	b.handler.ServeHTTP(w, r)
}

func (b *blobRecorder) served(layer v1.Layer) bool {
	digest, _ := layer.Digest()
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Contains(b.blobs, digest.String())
}

func pushImage(t *testing.T, host, repository string, copyStep string, base, profiles v1.Layer) string {
	t.Helper()
	return pushImageWithEnv(t, host, repository, []string{"PATH=/bin", "AIM_ID=org/model", "AIM_BASE_IMAGE_REF=example.com/aim-base:1"}, copyStep, base, profiles)
}

func pushImageWithEnv(t *testing.T, host, repository string, env []string, copyStep string, base, profiles v1.Layer) string {
	t.Helper()
	image, err := mutate.Append(empty.Image,
		mutate.Addendum{Layer: base, History: v1.History{CreatedBy: "RUN install the runtime"}},
		mutate.Addendum{Layer: profiles, History: v1.History{CreatedBy: copyStep}},
	)
	if err != nil {
		t.Fatal(err)
	}
	image, err = mutate.Config(image, v1.Config{Env: env})
	if err != nil {
		t.Fatal(err)
	}
	reference := host + "/" + repository + ":1.0"
	parsed, err := name.ParseReference(reference)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(parsed, image); err != nil {
		t.Fatal(err)
	}
	return reference
}

func TestReadImageReadsTheProfileLayersTheHistoryNames(t *testing.T) {
	recorder := &blobRecorder{handler: registry.New(registry.Logger(log.New(io.Discard, "", 0)))}
	server := httptest.NewServer(recorder)
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")

	const profiles = profilesDirectory + "/"
	base := layerOf(t, map[string]string{
		profiles + "general/general-fp8-latency.yaml": profileYAML("org/general"),
		"opt/runtime/big.bin":                         strings.Repeat("x", 4096),
	})
	bound := layerOf(t, map[string]string{
		profiles + "org/model/mi300x-fp8-latency.yaml":  profileYAML("org/model", "*.json", "*.safetensors"),
		profiles + "org/model/mi300x-bf16-latency.yaml": profileYAML("org/model-bf16"),
	})

	reference := pushImage(t, host, "aim-model", "COPY profiles/org/model/ /workspace/aim-runtime/profiles/org/model/ # buildkit", base, bound)
	locked, err := ReadImage(context.Background(), reference, nil)
	if err != nil {
		t.Fatal(err)
	}
	if recorder.served(base) {
		t.Error("read the base layer, though the history names the layer with the profiles")
	}
	if locked.AimID != "org/model" || !strings.HasPrefix(locked.Digest, "sha256:") {
		t.Errorf("image = %+v", locked)
	}
	var got []string
	for _, profile := range locked.Profiles {
		for _, source := range profile.ModelSources {
			got = append(got, fmt.Sprintf("%s %s %v", profile.Name, source.SourceURI, source.DownloadFilter))
		}
	}
	want := []string{
		"mi300x-bf16-latency hf://org/model-bf16 <nil>",
		"mi300x-fp8-latency hf://org/model &{[*.json *.safetensors] []}",
	}
	if !slices.Equal(got, want) {
		t.Errorf("profiles:\n got %q\nwant %q", got, want)
	}

	// Without the hint every layer is read; the general profile is still
	// dropped because the image has profiles of its own AIM_ID.
	reference = pushImage(t, host, "aim-unhinted", "RUN build", base, bound)
	unhinted, err := ReadImage(context.Background(), reference, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !recorder.served(base) {
		t.Error("did not read the base layer, though the history names no layer with profiles")
	}
	if !reflect.DeepEqual(unhinted.Profiles, locked.Profiles) {
		t.Errorf("profiles without the hint = %+v, want %+v", unhinted.Profiles, locked.Profiles)
	}

	// A base image has no AIM_ID: the general profiles of the hinted layer
	// are all it has, so the large layers stay unread.
	runtime := layerOf(t, map[string]string{"opt/runtime/huge.bin": strings.Repeat("y", 4096)})
	general := layerOf(t, map[string]string{profiles + "general/vllm-mi300x-fp8-latency.yaml": profileYAML("")})
	reference = pushImageWithEnv(t, host, "aim-base", []string{"PATH=/bin"}, "COPY assets/profiles/general /workspace/aim-runtime/profiles/general", runtime, general)
	baseImage, err := ReadImage(context.Background(), reference, nil)
	if err != nil {
		t.Fatal(err)
	}
	if recorder.served(runtime) {
		t.Error("read the runtime layer of a base image whose history names its profile layer")
	}
	if len(baseImage.Profiles) != 1 || len(baseImage.Profiles[0].ModelSources) != 0 {
		t.Errorf("base image profiles = %+v, want one without model sources", baseImage.Profiles)
	}
}

// fakeImages answers like a registry holding one AIM image.
type fakeImages struct {
	images map[string]*LockedImage
	lists  map[string][]string
	reads  int
}

func (f *fakeImages) Image(_ context.Context, image string) (*LockedImage, error) {
	f.reads++
	if locked, ok := f.images[image]; ok {
		return locked, nil
	}
	return nil, fmt.Errorf("MANIFEST_UNKNOWN")
}

func (f *fakeImages) List(_ context.Context, _ string, _ aimv1alpha1.AIMClusterModelSourceSpec, filter aimv1alpha1.ModelSourceFilter) ([]string, error) {
	return f.lists[filter.Image], nil
}

const imageModelsYAML = `
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterModel
metadata:
  name: served
spec:
  image: registry.example.com/aim-model:1.0
---
apiVersion: aim.eai.amd.com/v1alpha1
kind: AIMClusterModelSource
metadata:
  name: catalog
spec:
  filters:
  - image: registry.example.com/aim-model
    versions: [">=1.0"]
---
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMModel
metadata:
  name: gone
spec:
  image: registry.example.com/aim-missing:1.0
---
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMModel
metadata:
  name: undiscovered
spec:
  image: registry.example.com/aim-model:1.0
  discovery:
    extractMetadata: false
---
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMModel
metadata:
  name: bare
spec:
  modelSources:
  - modelId: org/model
    sourceUri: hf://org/model
`

func TestResolveReadsImageModelsAndTheLockReplaysThem(t *testing.T) {
	root := writeBundle(t, map[string]string{"models.yaml": imageModelsYAML})
	documents, err := LoadDocuments(Open(root, ""))
	if err != nil {
		t.Fatal(err)
	}
	json := &aimv1alpha1.AIMDownloadFilter{Include: []string{"*.json"}}
	images := &fakeImages{
		images: map[string]*LockedImage{"registry.example.com/aim-model:1.0": {
			Image: "registry.example.com/aim-model:1.0", Digest: "sha256:1", AimID: "org/model",
			Profiles: []ImageProfile{
				{Name: "fp8-latency", ModelSources: []aimv1alpha1.AIMModelSource{{ModelID: "org/model", SourceURI: "hf://org/model", DownloadFilter: json}}},
				{Name: "fp8-throughput", ModelSources: []aimv1alpha1.AIMModelSource{{ModelID: "org/model", SourceURI: "hf://org/model", DownloadFilter: json}}},
				{Name: "bf16-latency", ModelSources: []aimv1alpha1.AIMModelSource{{ModelID: "org/model-bf16", SourceURI: "hf://org/model-bf16"}}},
			},
		}},
		lists: map[string][]string{"registry.example.com/aim-model": {"registry.example.com/aim-model:1.0"}},
	}
	resolution, err := Resolve(context.Background(), documents, images)
	if err != nil {
		t.Fatal(err)
	}
	if images.reads != 2 {
		t.Errorf("read %d images, want 2: the image two resources name is read once", images.reads)
	}

	var got []string
	for _, source := range resolution.Sources {
		got = append(got, source.SourceURI+" by "+strings.Join(source.RequiredBy, "; "))
	}
	want := []string{
		"hf://org/model by AIMClusterModel served (profiles fp8-latency, fp8-throughput); " +
			"AIMClusterModelSource catalog (image registry.example.com/aim-model:1.0, profiles fp8-latency, fp8-throughput)",
		"hf://org/model-bf16 by AIMClusterModel served (profile bf16-latency); " +
			"AIMClusterModelSource catalog (image registry.example.com/aim-model:1.0, profile bf16-latency)",
	}
	if !slices.Equal(got, want) {
		t.Errorf("sources:\n got %q\nwant %q", got, want)
	}
	unresolved := map[string]string{}
	for _, issue := range resolution.Unresolved {
		unresolved[issue.Resource] = issue.Reason
		if issue.NeedsRegistry {
			t.Errorf("%s needs registry access, though the registry was read: %s", issue.Resource, issue.Reason)
		}
	}
	for resource, reason := range map[string]string{
		"AIMModel gone":         "could not be read: MANIFEST_UNKNOWN",
		"AIMModel undiscovered": "extractMetadata is false",
		"AIMModel bare":         "none of spec.image, spec.modelId or spec.profiles is set",
	} {
		if !strings.Contains(unresolved[resource], reason) {
			t.Errorf("%s: reason %q does not say %q", resource, unresolved[resource], reason)
		}
	}
	if len(unresolved) != 3 {
		t.Errorf("unresolved = %v, want the 3 resources above", unresolved)
	}

	lock := &Lock{Images: resolution.Images, ImageLists: resolution.ImageLists}
	replayed, err := Resolve(context.Background(), documents, LockImages(lock))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(replayed.Sources, resolution.Sources) {
		t.Errorf("the lock resolves to %+v, want %+v", replayed.Sources, resolution.Sources)
	}

	offline, err := Resolve(context.Background(), documents, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(offline.Sources) != 0 {
		t.Errorf("resolved %d sources without registry access, want 0", len(offline.Sources))
	}
	for _, issue := range offline.Unresolved {
		if issue.Resource == "AIMClusterModel served" && !strings.Contains(issue.Reason, "resolve the bundle with registry access") {
			t.Errorf("reason without registry access = %q", issue.Reason)
		}
		if pending := strings.Contains(issue.Reason, "with registry access"); pending != issue.NeedsRegistry {
			t.Errorf("%s: needsRegistry = %v for %q; want it set exactly for the images not read", issue.Resource, issue.NeedsRegistry, issue.Reason)
		}
	}
}
