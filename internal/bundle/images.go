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
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"k8s.io/apimachinery/pkg/api/equality"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimclustermodelsource"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimmodel"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha2/aimprofile"
)

const (
	// profilesDirectory is where AIM images keep their profile YAMLs, as the
	// discovery Job reads them, without the leading slash of a layer path.
	profilesDirectory = "workspace/aim-runtime/profiles"
	// generalProfiles holds the profiles of images not bound to a model.
	generalProfiles = "general"
	// maxProfileBytes bounds a profile file, as the discovery log scanner does.
	maxProfileBytes = 8 << 20
)

// ErrImageNotRead is returned for an image the lock has not recorded.
var ErrImageNotRead = errors.New("not read from its registry yet")

// LockedImage is what the profiles inside an AIM image need: the image's
// AIM_ID and, per profile, the model sources discovery derives from it.
type LockedImage struct {
	// Image is the reference as the resources name it.
	Image string `json:"image"`
	// Digest is what Image pointed to when it was read.
	Digest   string         `json:"digest"`
	AimID    string         `json:"aimId,omitempty"`
	Profiles []ImageProfile `json:"profiles"`
}

// ImageProfile is one profile of an AIM image.
type ImageProfile struct {
	Name         string                       `json:"name"`
	ModelSources []aimv1alpha1.AIMModelSource `json:"modelSources,omitempty"`
}

// ImageList is the images an AIMClusterModelSource image filter selected.
type ImageList struct {
	Source   string                        `json:"source"`
	Registry string                        `json:"registry,omitempty"`
	Versions []string                      `json:"versions,omitempty"`
	Filter   aimv1alpha1.ModelSourceFilter `json:"filter"`
	Images   []string                      `json:"images"`
}

func (l ImageList) matches(source string, spec aimv1alpha1.AIMClusterModelSourceSpec, filter aimv1alpha1.ModelSourceFilter) bool {
	return l.Source == source && l.Registry == spec.Registry && slices.Equal(l.Versions, spec.Versions) &&
		equality.Semantic.DeepEqual(l.Filter, filter)
}

// Images is what Resolve needs from container registries.
type Images interface {
	// Image returns the profiles inside an AIM image.
	Image(ctx context.Context, image string) (*LockedImage, error)
	// List returns the images an image filter of the AIMClusterModelSource
	// named source selects, as the controller lists them.
	List(ctx context.Context, source string, spec aimv1alpha1.AIMClusterModelSourceSpec, filter aimv1alpha1.ModelSourceFilter) ([]string, error)
}

// ImageLookup answers Resolve from, in order, the lock, the store and the
// registries. The profiles of an image digest never change, so they are read
// once; which digest a tag points to, and which tags a filter selects, are
// looked up again only with Refresh.
type ImageLookup struct {
	// Lock and Store answer for what they recorded; either may be empty.
	Lock  *Lock
	Store Store
	// Refresh looks tags up again instead of taking them from the lock and
	// the store.
	Refresh bool
	// Offline answers only from the lock and the store.
	Offline bool
	// Progress, if set, is told which image and layer is being read.
	Progress func(string)
}

// LockImages answers from what a lock recorded, without registry access.
func LockImages(lock *Lock) Images {
	return &ImageLookup{Lock: lock, Offline: true}
}

func (l *ImageLookup) Image(ctx context.Context, image string) (*LockedImage, error) {
	if !l.Refresh {
		if l.Lock != nil {
			for i := range l.Lock.Images {
				if l.Lock.Images[i].Image == image {
					return &l.Lock.Images[i], nil
				}
			}
		}
		if cached, ok := l.Store.cachedImage(image); ok {
			return cached, nil
		}
	}
	if l.Offline {
		return nil, ErrImageNotRead
	}
	l.progress("reading " + image)
	descriptor, err := imageDescriptor(ctx, image)
	if err != nil {
		return nil, err
	}
	locked, ok := l.Store.imageByDigest(image, descriptor.Digest.String())
	if !ok {
		if locked, err = readProfiles(ctx, image, descriptor, l.progress); err != nil {
			return nil, err
		}
	}
	l.Store.storeImage(locked)
	return locked, nil
}

func (l *ImageLookup) List(ctx context.Context, source string, spec aimv1alpha1.AIMClusterModelSourceSpec, filter aimv1alpha1.ModelSourceFilter) ([]string, error) {
	if !l.Refresh {
		if l.Lock != nil {
			for _, list := range l.Lock.ImageLists {
				if list.matches(source, spec, filter) {
					return list.Images, nil
				}
			}
		}
		if images, ok := l.Store.cachedImageList(source, spec, filter); ok {
			return images, nil
		}
	}
	if l.Offline {
		return nil, ErrImageNotRead
	}
	l.progress("listing the tags of " + filter.Image)
	result := aimclustermodelsource.NewRegistryClient(nil, "").FetchFilter(ctx, spec, filter)
	if result.Error != nil {
		return nil, registryError(result.Error)
	}
	images := make([]string, 0, len(result.Images))
	for _, image := range result.Images {
		images = append(images, image.ToImageURI())
	}
	l.Store.storeImageList(source, spec, filter, images)
	return images, nil
}

func (l *ImageLookup) progress(message string) {
	if l.Progress != nil {
		l.Progress(message)
	}
}

// ReadImage reads the profiles inside an AIM image from its registry: the
// YAML files under /workspace/aim-runtime/profiles/$AIM_ID and general, which
// the controller's discovery Job emits, parsed into the catalog the
// controller builds from them.
func ReadImage(ctx context.Context, image string, progress func(string)) (*LockedImage, error) {
	descriptor, err := imageDescriptor(ctx, image)
	if err != nil {
		return nil, err
	}
	return readProfiles(ctx, image, descriptor, progress)
}

// imageDescriptor reads which manifest image points to, with the credentials
// of docker login or podman login.
func imageDescriptor(ctx context.Context, image string) (*remote.Descriptor, error) {
	ref, err := name.ParseReference(image)
	if err != nil {
		return nil, err
	}
	descriptor, err := remote.Get(ref, remote.WithAuthFromKeychain(authn.DefaultKeychain), remote.WithContext(ctx))
	if err != nil {
		return nil, registryError(err)
	}
	return descriptor, nil
}

// readProfiles reads the profiles of the image descriptor points to. It
// first reads the layers whose build step mentions the profiles directory.
// Only when those hold no profiles, or none of the image's AIM_ID, does it
// read every layer, which can mean downloading the whole image.
func readProfiles(ctx context.Context, image string, descriptor *remote.Descriptor, progress func(string)) (*LockedImage, error) {
	if progress == nil {
		progress = func(string) {}
	}
	img, err := descriptor.Image()
	if err != nil {
		return nil, registryError(err)
	}
	config, err := img.ConfigFile()
	if err != nil {
		return nil, registryError(err)
	}
	layers, err := img.Layers()
	if err != nil {
		return nil, registryError(err)
	}
	aimID := envValue(config.Config.Env, constants.EnvAIMID)
	wanted := profileMatcher(aimID)

	var profiles map[string][]byte
	if hinted := profileLayers(config.History, len(layers)); len(hinted) > 0 {
		if profiles, err = readLayers(ctx, image, layers, hinted, wanted, progress); err != nil {
			return nil, err
		}
	}
	if len(profiles) == 0 || (aimID != "" && !hasProfilesOf(profiles, aimID)) {
		all := make([]int, len(layers))
		for i := range all {
			all[i] = i
		}
		if profiles, err = readLayers(ctx, image, layers, all, wanted, progress); err != nil {
			return nil, err
		}
	}
	if len(profiles) == 0 {
		return nil, fmt.Errorf("has no profile YAMLs under /%s/%s", profilesDirectory, profileDirectories(aimID))
	}

	configMap, err := aimmodel.BuildDiscoveryCacheConfigMap(aimmodel.DiscoveryCacheInput{
		Name:         "discovery",
		Profiles:     profiles,
		OrderedPaths: discoveryOrder(profiles, aimID),
		SourceImage:  image,
		AimID:        aimID,
		BaseImage:    envValue(config.Config.Env, constants.EnvAIMBaseImageRef),
	})
	if err != nil {
		return nil, err
	}
	catalog, err := aimprofile.ParseDiscoveryCatalog(configMap)
	if err != nil {
		return nil, err
	}
	locked := &LockedImage{Image: image, Digest: descriptor.Digest.String(), AimID: aimID, Profiles: []ImageProfile{}}
	for _, item := range catalog.Profiles {
		locked.Profiles = append(locked.Profiles, ImageProfile{Name: item.Name, ModelSources: item.Spec.ModelSources})
	}
	return locked, nil
}

// profileMatcher reports whether a layer path is a file the discovery Job
// emits: a *.yaml file anywhere under the AIM_ID or general directory.
func profileMatcher(aimID string) func(string) bool {
	return func(file string) bool {
		relative, ok := strings.CutPrefix(file, profilesDirectory+"/")
		if !ok || !strings.HasSuffix(path.Base(relative), ".yaml") {
			return false
		}
		return (aimID != "" && strings.HasPrefix(relative, aimID+"/")) || strings.HasPrefix(relative, generalProfiles+"/")
	}
}

func profileDirectories(aimID string) string {
	if aimID == "" {
		return generalProfiles
	}
	return "{" + aimID + "," + generalProfiles + "}"
}

func hasProfilesOf(profiles map[string][]byte, aimID string) bool {
	for relative := range profiles {
		if strings.HasPrefix(relative, aimID+"/") {
			return true
		}
	}
	return false
}

// discoveryOrder lists the profiles in the order the discovery Job emits
// them: the AIM_ID directory, then general, each sorted bytewise.
func discoveryOrder(profiles map[string][]byte, aimID string) []string {
	order := make([]string, 0, len(profiles))
	for relative := range profiles {
		order = append(order, relative)
	}
	rank := func(relative string) int {
		if aimID != "" && strings.HasPrefix(relative, aimID+"/") {
			return 0
		}
		return 1
	}
	slices.SortFunc(order, func(a, b string) int {
		if rank(a) != rank(b) {
			return rank(a) - rank(b)
		}
		return strings.Compare(a, b)
	})
	return order
}

// profileLayers returns the indexes of the layers whose history entry copies
// or writes the profiles directory, or nil when the history does not line up
// with the layers.
func profileLayers(history []v1.History, layerCount int) []int {
	var hinted []int
	layer := 0
	for _, entry := range history {
		if entry.EmptyLayer {
			continue
		}
		if strings.Contains(entry.CreatedBy, "aim-runtime/profiles") {
			hinted = append(hinted, layer)
		}
		layer++
	}
	if layer != layerCount {
		return nil
	}
	return hinted
}

// readLayers returns the wanted files of the image as the listed layers
// stack them, keyed by their path under the profiles directory. Upper layers
// win, and their whiteouts hide what lower layers hold.
func readLayers(ctx context.Context, image string, layers []v1.Layer, indexes []int, wanted func(string) bool, progress func(string)) (map[string][]byte, error) {
	files := map[string][]byte{}
	decided := map[string]bool{}
	var hidden []string
	for position, index := range slices.Backward(indexes) {
		size, _ := layers[index].Size()
		progress(fmt.Sprintf("reading %s: layer %d of %d (%s)", image, len(indexes)-position, len(indexes), formatSize(size)))
		hides, err := readLayer(ctx, layers[index], wanted, hidden, decided, files)
		if err != nil {
			return nil, fmt.Errorf("read layer %d: %w", index+1, registryError(err))
		}
		hidden = append(hidden, hides...)
	}
	return files, nil
}

// readLayer adds the wanted files of one layer that no upper layer decided
// or hid, and returns the paths the layer's whiteouts hide from lower ones.
func readLayer(ctx context.Context, layer v1.Layer, wanted func(string) bool, hidden []string, decided map[string]bool, files map[string][]byte) ([]string, error) {
	stream, err := layer.Uncompressed()
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()

	var hides []string
	inLayer := map[string][]byte{}
	reader := tar.NewReader(stream)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return hides, nil
		}
		if err != nil {
			return nil, err
		}
		file := strings.TrimPrefix(path.Clean("/"+header.Name), "/")
		directory, base := path.Split(file)
		switch {
		case base == ".wh..wh..opq":
			hides = append(hides, strings.TrimSuffix(directory, "/"))
			continue
		case strings.HasPrefix(base, ".wh."):
			hides = append(hides, directory+strings.TrimPrefix(base, ".wh."))
			continue
		}
		if decided[file] || isHidden(file, hidden) {
			continue
		}
		decided[file] = true
		if !wanted(file) {
			continue
		}
		relative := strings.TrimPrefix(file, profilesDirectory+"/")
		switch header.Typeflag {
		case tar.TypeReg:
			content, err := io.ReadAll(io.LimitReader(reader, maxProfileBytes))
			if err != nil {
				return nil, err
			}
			inLayer[file] = content
			files[relative] = content
		case tar.TypeLink:
			target := strings.TrimPrefix(path.Clean("/"+header.Linkname), "/")
			if content, ok := inLayer[target]; ok {
				files[relative] = content
			}
		}
	}
}

func isHidden(file string, hidden []string) bool {
	for _, prefix := range hidden {
		if file == prefix || strings.HasPrefix(file, prefix+"/") {
			return true
		}
	}
	return false
}

func envValue(env []string, key string) string {
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, key+"="); ok {
			return value
		}
	}
	return ""
}

// registryError says what to do about a registry refusing access.
func registryError(err error) error {
	var transportErr *transport.Error
	if errors.As(err, &transportErr) {
		switch transportErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("%w; log in with docker login or podman login if the registry needs credentials", err)
		case http.StatusNotFound:
			return fmt.Errorf("%w; check the repository and tag", err)
		}
	}
	return err
}

func formatSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	value, suffix := float64(bytes), "KMGT"
	exponent := -1
	for value >= unit && exponent < len(suffix)-1 {
		value /= unit
		exponent++
	}
	return fmt.Sprintf("%.1f %ciB", value, suffix[exponent])
}
