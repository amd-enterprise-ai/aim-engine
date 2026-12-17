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
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/yaml"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	"github.com/amd-enterprise-ai/aim-engine/internal/v1alpha1/aimartifact"
)

const (
	lockAPIVersion = "aimctl.eai.amd.com/v1alpha1"
	lockKind       = "BundleLock"
	// defaultRevision is the revision of a hf:// source, which names none.
	defaultRevision = "main"
)

// Lock pins what a bundle holds: every model source with the revision and the
// files that were selected for it, with their sizes and checksums. The
// air-gapped side works only from the lock, never resolving anything again.
type Lock struct {
	APIVersion string         `json:"apiVersion"`
	Kind       string         `json:"kind"`
	ResolvedAt time.Time      `json:"resolvedAt"`
	Sources    []LockedSource `json:"sources"`
	Unresolved []Issue        `json:"unresolved,omitempty"`
	// Images and ImageLists record what the registries said when the bundle
	// was resolved, so the air-gapped side resolves image models the same way.
	Images     []LockedImage `json:"images,omitempty"`
	ImageLists []ImageList   `json:"imageLists,omitempty"`
}

// LockedSource is one model source of a bundle.
type LockedSource struct {
	ModelID   string `json:"modelId"`
	SourceURI string `json:"sourceUri"`
	// DownloadFilter is the model source's own filter. The sideloaded artifact
	// declares the same one, so the AIMProfileCaches of the source adopt it.
	DownloadFilter *aimv1alpha1.AIMDownloadFilter `json:"downloadFilter,omitempty"`
	// FileFilter selected the files: the download filter, else the runtime
	// config's, else the hf:// default, as for a download Job.
	FileFilter *aimv1alpha1.AIMDownloadFilter `json:"fileFilter,omitempty"`
	Revision   string                         `json:"revision"`
	TotalBytes int64                          `json:"totalBytes"`
	Files      []LockedFile                   `json:"files"`
	RequiredBy []string                       `json:"requiredBy"`
}

// LockedFile is a file of a model source. Large files have the SHA-256 the
// Hub stores them under, small ones their git blob SHA-1.
type LockedFile struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256,omitempty"`
	GitSHA1 string `json:"gitSha1,omitempty"`
}

// Name is how commands refer to the source: its model ID, or its URI.
func (s LockedSource) Name() string {
	if s.ModelID != "" {
		return s.ModelID
	}
	return s.SourceURI
}

// ReadLock reads the lock file of the bundle at root.
func ReadLock(root string) (*Lock, error) {
	content, err := os.ReadFile(filepath.Join(root, LockFileName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s has no %s yet: resolve the bundle first", root, LockFileName)
	}
	if err != nil {
		return nil, err
	}
	lock := &Lock{}
	if err := yaml.UnmarshalStrict(content, lock); err != nil {
		return nil, fmt.Errorf("read %s: %w", LockFileName, err)
	}
	if lock.APIVersion != lockAPIVersion || lock.Kind != lockKind {
		return nil, fmt.Errorf("%s is a %s %s, not a %s %s", LockFileName, lock.APIVersion, lock.Kind, lockAPIVersion, lockKind)
	}
	return lock, nil
}

// WriteLock replaces the lock file of the bundle at root.
func WriteLock(root string, lock *Lock) error {
	content, err := yaml.Marshal(lock)
	if err != nil {
		return err
	}
	temporary := filepath.Join(root, "."+LockFileName+".tmp")
	if err := os.WriteFile(temporary, content, 0o644); err != nil {
		return err
	}
	return os.Rename(temporary, filepath.Join(root, LockFileName))
}

// Select returns the sources named by model ID or source URI, or every source
// when names is empty.
func (l *Lock) Select(names []string) ([]LockedSource, error) {
	if len(names) == 0 {
		return l.Sources, nil
	}
	var selected []LockedSource
	for _, name := range names {
		var matches []LockedSource
		for _, source := range l.Sources {
			if source.ModelID == name || source.SourceURI == name {
				matches = append(matches, source)
			}
		}
		switch len(matches) {
		case 0:
			return nil, fmt.Errorf("the bundle has no model source %q; it has %s", name, strings.Join(l.sourceNames(), ", "))
		case 1:
		default:
			return nil, fmt.Errorf("%q names %d model sources with different download filters; select them by source URI", name, len(matches))
		}
		if !slices.ContainsFunc(selected, func(s LockedSource) bool { return s.Key() == matches[0].Key() }) {
			selected = append(selected, matches[0])
		}
	}
	return selected, nil
}

func (l *Lock) sourceNames() []string {
	names := make([]string, 0, len(l.Sources))
	for _, source := range l.Sources {
		names = append(names, source.Name())
	}
	return names
}

// Key identifies the files the source selects; it equals the Key of the
// resolved Source it was locked from.
func (s LockedSource) Key() string {
	return sourceKey(aimv1alpha1.AIMModelSource{SourceURI: s.SourceURI, DownloadFilter: s.DownloadFilter})
}

// RepositoryReader reads the files of a Hub repository.
type RepositoryReader interface {
	Repository(ctx context.Context, repo, revision string) (*Repository, error)
}

// BuildLock pins every resolved source: the revision its repository is at
// and the files the source selects. A repository previous already pins keeps
// its revision; pass nil to pin every repository at its latest revision. A
// source that cannot be pinned is listed as unresolved with the reason.
// onSource is called before each source.
func BuildLock(ctx context.Context, resolution *Resolution, hub RepositoryReader, previous *Lock, onSource func(Source)) (*Lock, error) {
	pinned := map[string]string{}
	if previous != nil {
		for _, source := range previous.Sources {
			if repo, ok := strings.CutPrefix(source.SourceURI, "hf://"); ok && source.Revision != "" {
				pinned[repo] = source.Revision
			}
		}
	}
	lock := &Lock{
		APIVersion: lockAPIVersion,
		Kind:       lockKind,
		ResolvedAt: time.Now().UTC().Truncate(time.Second),
		Sources:    []LockedSource{},
		Unresolved: slices.Clone(resolution.Unresolved),
		Images:     resolution.Images,
		ImageLists: resolution.ImageLists,
	}
	repositories := map[string]*Repository{}
	for _, source := range resolution.Sources {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if onSource != nil {
			onSource(source)
		}
		unresolved := func(reason string) {
			for _, requiredBy := range source.RequiredBy {
				lock.Unresolved = append(lock.Unresolved, Issue{Resource: requiredBy, Reason: source.SourceURI + ": " + reason})
			}
		}
		repo, ok := strings.CutPrefix(source.SourceURI, "hf://")
		if !ok {
			unresolved("only hf:// sources can be bundled yet")
			continue
		}
		repository, cached := repositories[repo]
		if !cached {
			revision := defaultRevision
			if pin, ok := pinned[repo]; ok {
				revision = pin
			}
			var err error
			repository, err = hub.Repository(ctx, repo, revision)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				unresolved(err.Error())
				continue
			}
			repositories[repo] = repository
		}
		lock.Sources = append(lock.Sources, lockSource(source, repository, resolution.RuntimeConfig))
	}
	return lock, nil
}

func lockSource(source Source, repository *Repository, runtimeConfig *aimv1alpha1.AIMRuntimeConfigCommon) LockedSource {
	fileFilter := aimartifact.ResolveDownloadFilter(&aimv1alpha1.AIMArtifact{
		Spec: aimv1alpha1.AIMArtifactSpec{SourceURI: source.SourceURI, DownloadFilter: source.DownloadFilter},
	}, runtimeConfig)

	paths := make([]string, 0, len(repository.Files))
	byPath := make(map[string]LockedFile, len(repository.Files))
	for _, file := range repository.Files {
		paths = append(paths, file.Path)
		byPath[file.Path] = file
	}
	locked := LockedSource{
		ModelID:        source.ModelID,
		SourceURI:      source.SourceURI,
		DownloadFilter: source.DownloadFilter,
		FileFilter:     fileFilter,
		Revision:       repository.Revision,
		Files:          []LockedFile{},
		RequiredBy:     source.RequiredBy,
	}
	for _, selected := range SelectFiles(paths, fileFilter) {
		file := byPath[selected]
		locked.Files = append(locked.Files, file)
		locked.TotalBytes += file.Size
	}
	return locked
}
