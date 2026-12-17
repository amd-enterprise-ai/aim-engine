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
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// FieldManager owns the fields aimctl applies.
const FieldManager = "aimctl"

// dockerHub is the registry of images that name none.
const dockerHub = "docker.io"

// RegistryRewrite points the images of one registry at another, e.g. at the
// mirror an air-gapped cluster pulls from.
type RegistryRewrite struct {
	From string
	To   string
}

// ParseRegistryRewrite parses "FROM=TO", e.g. "docker.io=registry.internal:5000".
func ParseRegistryRewrite(value string) (RegistryRewrite, error) {
	from, to, ok := strings.Cut(value, "=")
	from, to = strings.TrimSuffix(strings.TrimSpace(from), "/"), strings.TrimSuffix(strings.TrimSpace(to), "/")
	if !ok || from == "" || to == "" {
		return RegistryRewrite{}, fmt.Errorf("invalid registry rewrite %q: want FROM=TO, e.g. docker.io=registry.internal:5000", value)
	}
	return RegistryRewrite{From: normalizeRegistry(from), To: to}, nil
}

// PrepareForApply returns the document's object as aimctl applies it: in
// namespace when it is namespaced and names none, without server-set fields,
// and with its images rewritten. It also returns how many images changed.
func PrepareForApply(document Document, namespace string, namespaced bool, rewrites []RegistryRewrite) (*unstructured.Unstructured, int) {
	object := document.Object.DeepCopy()
	if namespaced && object.GetNamespace() == "" {
		object.SetNamespace(namespace)
	}
	if !namespaced {
		object.SetNamespace("")
	}
	unstructured.RemoveNestedField(object.Object, "status")
	for _, field := range []string{"resourceVersion", "uid", "creationTimestamp", "generation", "managedFields"} {
		unstructured.RemoveNestedField(object.Object, "metadata", field)
	}
	return object, rewriteImages(object, rewrites)
}

// Apply server-side applies object, taking over fields other managers set.
// A dry run only validates it.
func Apply(ctx context.Context, c client.Client, object *unstructured.Unstructured, dryRun bool) error {
	options := []client.PatchOption{client.FieldOwner(FieldManager), client.ForceOwnership}
	if dryRun {
		options = append(options, client.DryRunAll)
	}
	return c.Patch(ctx, object, client.Apply, options...) //nolint:staticcheck // unstructured objects have no apply configuration
}

// rewriteImages rewrites every image reference under spec: the image and
// baseImage fields of any resource, and the registry and images of an
// AIMClusterModelSource, whose images without a registry use spec.registry.
func rewriteImages(object *unstructured.Unstructured, rewrites []RegistryRewrite) int {
	if len(rewrites) == 0 {
		return 0
	}
	spec, ok := object.Object["spec"].(map[string]any)
	if !ok {
		return 0
	}
	changed := 0
	if object.GetKind() == "AIMClusterModelSource" {
		registry, _ := spec["registry"].(string)
		if registry == "" {
			registry = dockerHub
		}
		for _, rewrite := range rewrites {
			if normalizeRegistry(registry) == rewrite.From {
				spec["registry"] = rewrite.To
				changed++
				break
			}
		}
		if images, ok := spec["images"].([]any); ok {
			for i, image := range images {
				ref, ok := image.(string)
				if !ok || !hasRegistry(ref) {
					continue
				}
				if rewritten, ok := rewriteImage(ref, rewrites); ok {
					images[i] = rewritten
					changed++
				}
			}
		}
	}
	walkImageFields(spec, func(ref string) (string, bool) {
		rewritten, ok := rewriteImage(ref, rewrites)
		if ok {
			changed++
		}
		return rewritten, ok
	})
	return changed
}

func walkImageFields(value any, rewrite func(string) (string, bool)) {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if ref, ok := child.(string); ok && (key == "image" || key == "baseImage") && ref != "" {
				if rewritten, ok := rewrite(ref); ok {
					typed[key] = rewritten
				}
				continue
			}
			walkImageFields(child, rewrite)
		}
	case []any:
		for _, child := range typed {
			walkImageFields(child, rewrite)
		}
	}
}

// rewriteImage moves ref to the registry its rewrite names. An image without
// a registry is on Docker Hub, where a single-segment name is under library/.
func rewriteImage(ref string, rewrites []RegistryRewrite) (string, bool) {
	registry, repository := splitImage(ref)
	for _, rewrite := range rewrites {
		if registry == rewrite.From {
			return rewrite.To + "/" + repository, true
		}
	}
	return ref, false
}

func splitImage(ref string) (registry, repository string) {
	if !hasRegistry(ref) {
		if !strings.Contains(ref, "/") {
			ref = "library/" + ref
		}
		return dockerHub, ref
	}
	registry, repository, _ = strings.Cut(ref, "/")
	return normalizeRegistry(registry), repository
}

// hasRegistry reports whether ref starts with a registry host, which has a
// dot or a port, or is localhost.
func hasRegistry(ref string) bool {
	first, _, found := strings.Cut(ref, "/")
	return found && (strings.ContainsAny(first, ".:") || first == "localhost")
}

func normalizeRegistry(registry string) string {
	if registry == "index.docker.io" || registry == "registry-1.docker.io" {
		return dockerHub
	}
	return registry
}
