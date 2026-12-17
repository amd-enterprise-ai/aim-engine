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
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
)

// DefaultCacheDirName is the cache directory inside a bundle directory.
const DefaultCacheDirName = ".aimctl"

// Bundle locates a bundle: the directory with its resources and lock file,
// and the cache with its model files and the results of expensive lookups.
type Bundle struct {
	Dir   string
	Cache Store
}

// Open locates the bundle in dir with its cache in cache, or in dir's
// .aimctl directory when cache is empty.
func Open(dir, cache string) Bundle {
	if cache == "" {
		cache = filepath.Join(dir, DefaultCacheDirName)
	}
	return Bundle{Dir: dir, Cache: Store{Root: cache}}
}

// Store is a cache directory. Model files are kept in the layout of the
// Hugging Face hub cache, under hub/: one models--ORG--NAME directory per
// repository, with the files named by checksum in blobs/ and each pinned
// revision as links in snapshots/REVISION/. What lookups found that cannot
// change is kept under metadata/.
type Store struct {
	Root string
}

// HubDir is the Hugging Face hub cache of the store.
func (s Store) HubDir() string {
	return filepath.Join(s.Root, "hub")
}

// RepositoryDir is where the files of the repository of source are.
func (s Store) RepositoryDir(source LockedSource) string {
	return hubRepositoryDir(s.HubDir(), repositoryOf(source))
}

// SnapshotDir is where the files of source appear at its pinned revision.
func (s Store) SnapshotDir(source LockedSource) string {
	return filepath.Join(s.RepositoryDir(source), "snapshots", source.Revision)
}

// BlobPath is where the content of file is stored.
func (s Store) BlobPath(source LockedSource, file LockedFile) string {
	return filepath.Join(s.RepositoryDir(source), "blobs", blobName(file))
}

func hubRepositoryDir(hub, repo string) string {
	return filepath.Join(hub, "models--"+strings.ReplaceAll(repo, "/", "--"))
}

func repositoryOf(source LockedSource) string {
	return strings.TrimPrefix(source.SourceURI, "hf://")
}

// blobName is the name the Hugging Face hub cache gives a file's blob: the
// SHA-256 of an LFS file, the git blob SHA-1 of any other.
func blobName(file LockedFile) string {
	switch {
	case file.SHA256 != "":
		return file.SHA256
	case file.GitSHA1 != "":
		return file.GitSHA1
	}
	sum := sha256.Sum256([]byte(file.Path))
	return "unhashed-" + hex.EncodeToString(sum[:])
}

// LinkSnapshot makes the blobs of the files of source that are present appear
// under its snapshot directory, as relative links, and points refs/main at
// its revision, so that Hugging Face tools find them.
func (s Store) LinkSnapshot(source LockedSource) error {
	snapshot := s.SnapshotDir(source)
	for _, file := range source.Files {
		blob := s.BlobPath(source, file)
		if _, err := os.Stat(blob); err != nil {
			continue
		}
		link := filepath.Join(snapshot, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
			return err
		}
		target, err := filepath.Rel(filepath.Dir(link), blob)
		if err != nil {
			return err
		}
		if existing, err := os.Readlink(link); err == nil && existing == target {
			continue
		}
		_ = os.Remove(link)
		if err := os.Symlink(target, link); err != nil {
			return err
		}
	}
	refs := filepath.Join(s.RepositoryDir(source), "refs")
	if err := os.MkdirAll(refs, 0o755); err != nil {
		return err
	}
	return writeFileAtomically(filepath.Join(refs, defaultRevision), []byte(source.Revision))
}

// HuggingFaceHub is a hub cache of the Hugging Face tools.
type HuggingFaceHub struct {
	Dir string
	// SetBy names the environment variable Dir comes from, or is empty for
	// the default location.
	SetBy string
}

// HuggingFaceCache finds the hub cache of the Hugging Face tools on this
// machine the way they do: HF_HUB_CACHE, else HF_HOME/hub, else
// ~/.cache/huggingface/hub. Dir is empty when there is no home directory.
func HuggingFaceCache() HuggingFaceHub {
	if hub := os.Getenv("HF_HUB_CACHE"); hub != "" {
		return HuggingFaceHub{Dir: hub, SetBy: "HF_HUB_CACHE"}
	}
	if home := os.Getenv("HF_HOME"); home != "" {
		return HuggingFaceHub{Dir: filepath.Join(home, "hub"), SetBy: "HF_HOME"}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return HuggingFaceHub{}
	}
	return HuggingFaceHub{Dir: filepath.Join(home, ".cache", "huggingface", "hub")}
}

// Has reports whether the cache has a directory for the repository of
// source, so that it may have some of its files.
func (h HuggingFaceHub) Has(source LockedSource) bool {
	if h.Dir == "" {
		return false
	}
	info, err := os.Stat(hubRepositoryDir(h.Dir, repositoryOf(source)))
	return err == nil && info.IsDir()
}

// reuseBlob fills the blob of file from the same blob in another hub cache,
// as a hard link or else a copy, and checks its checksum. It reports false
// when the other cache does not have the blob or it does not match.
func (s Store) reuseBlob(ctx context.Context, otherHub string, source LockedSource, file LockedFile, progress func(int64)) (bool, error) {
	if otherHub == "" || sameDirectory(otherHub, s.HubDir()) {
		return false, nil
	}
	candidate := filepath.Join(hubRepositoryDir(otherHub, repositoryOf(source)), "blobs", blobName(file))
	if info, err := os.Stat(candidate); err != nil || info.Size() != file.Size {
		return false, nil
	}
	blob := s.BlobPath(source, file)
	if err := os.MkdirAll(filepath.Dir(blob), 0o755); err != nil {
		return false, err
	}
	partial := blob + ".incomplete"
	_ = os.Remove(partial)
	if err := os.Link(candidate, partial); err != nil {
		if err := copyFile(candidate, partial); err != nil {
			_ = os.Remove(partial)
			return false, err
		}
	}
	reason, err := verifyFile(ctx, partial, file, progress)
	if err != nil || reason != "" {
		_ = os.Remove(partial)
		return false, err
	}
	return true, os.Rename(partial, blob)
}

func sameDirectory(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

func copyFile(from, to string) error {
	input, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = input.Close() }()
	output, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		_ = output.Close()
		return err
	}
	return output.Close()
}

// metadataPath is where the cached result of a lookup is stored.
func (s Store) metadataPath(elements ...string) string {
	return filepath.Join(append([]string{s.Root, "metadata"}, elements...)...)
}

func (s Store) readMetadata(into any, elements ...string) bool {
	if s.Root == "" {
		return false
	}
	content, err := os.ReadFile(s.metadataPath(elements...))
	return err == nil && json.Unmarshal(content, into) == nil
}

// writeMetadata stores the result of a lookup. A cache that cannot be
// written only makes the next lookup slower, so failures are ignored.
func (s Store) writeMetadata(value any, elements ...string) {
	if s.Root == "" {
		return
	}
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return
	}
	file := s.metadataPath(elements...)
	if os.MkdirAll(filepath.Dir(file), 0o755) == nil {
		_ = writeFileAtomically(file, content)
	}
}

func writeFileAtomically(file string, content []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	if _, err := temporary.Write(content); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), file)
}

// lookupKey names the cached result of a lookup whose input is not a safe
// file name.
func lookupKey(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:16]) + ".json"
}

// pointer is a cached lookup of something that moves, like a tag or a
// branch, with when it was looked up.
type pointer struct {
	Name     string    `json:"name"`
	Target   string    `json:"target"`
	LookedUp time.Time `json:"lookedUp"`
}

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// CachedRepositories reads file lists from a Hub through the store. The file
// list of a commit never changes, so it is read once. The commit a branch
// points to is looked up again only with Refresh.
type CachedRepositories struct {
	Hub     RepositoryReader
	Store   Store
	Refresh bool
	// Lookups counts the requests to the Hub.
	Lookups int
}

func (c *CachedRepositories) Repository(ctx context.Context, repo, revision string) (*Repository, error) {
	commit := revision
	if !commitPattern.MatchString(revision) {
		commit = ""
		var branch pointer
		if !c.Refresh && c.Store.readMetadata(&branch, "hf", repo, "refs", revision+".json") {
			commit = branch.Target
		}
	}
	if commit != "" {
		cached := &Repository{}
		if c.Store.readMetadata(cached, "hf", repo, "commits", commit+".json") {
			return cached, nil
		}
	}
	c.Lookups++
	repository, err := c.Hub.Repository(ctx, repo, revision)
	if err != nil {
		return nil, err
	}
	c.Store.writeMetadata(repository, "hf", repo, "commits", repository.Revision+".json")
	if revision != repository.Revision {
		c.Store.writeMetadata(pointer{Name: revision, Target: repository.Revision, LookedUp: time.Now().UTC()}, "hf", repo, "refs", revision+".json")
	}
	return repository, nil
}

func (s Store) cachedImage(image string) (*LockedImage, bool) {
	var reference pointer
	if !s.readMetadata(&reference, "images", "references", lookupKey(image)) {
		return nil, false
	}
	return s.imageByDigest(image, reference.Target)
}

func (s Store) imageByDigest(image, digest string) (*LockedImage, bool) {
	locked := &LockedImage{}
	if !s.readMetadata(locked, "images", "digests", digestFileName(digest)) {
		return nil, false
	}
	locked.Image = image
	return locked, true
}

func (s Store) storeImage(locked *LockedImage) {
	s.writeMetadata(locked, "images", "digests", digestFileName(locked.Digest))
	s.writeMetadata(pointer{Name: locked.Image, Target: locked.Digest, LookedUp: time.Now().UTC()}, "images", "references", lookupKey(locked.Image))
}

func digestFileName(digest string) string {
	return strings.ReplaceAll(digest, ":", "-") + ".json"
}

func imageListKey(source string, spec aimv1alpha1.AIMClusterModelSourceSpec, filter aimv1alpha1.ModelSourceFilter) string {
	key, _ := json.Marshal(ImageList{Source: source, Registry: spec.Registry, Versions: spec.Versions, Filter: filter})
	return lookupKey(string(key))
}

func (s Store) cachedImageList(source string, spec aimv1alpha1.AIMClusterModelSourceSpec, filter aimv1alpha1.ModelSourceFilter) ([]string, bool) {
	var list ImageList
	if !s.readMetadata(&list, "image-lists", imageListKey(source, spec, filter)) || !list.matches(source, spec, filter) {
		return nil, false
	}
	return list.Images, true
}

func (s Store) storeImageList(source string, spec aimv1alpha1.AIMClusterModelSourceSpec, filter aimv1alpha1.ModelSourceFilter, images []string) {
	s.writeMetadata(ImageList{Source: source, Registry: spec.Registry, Versions: spec.Versions, Filter: filter, Images: images},
		"image-lists", imageListKey(source, spec, filter))
}

// relativeTo returns target relative to base for messages, or target when it
// is not inside base.
func relativeTo(base, target string) string {
	relative, err := filepath.Rel(base, target)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return target
	}
	return relative
}

// Describe names where source's files appear, relative to the bundle
// directory when the cache is inside it.
func (b Bundle) Describe(source LockedSource) string {
	return path.Clean(filepath.ToSlash(relativeTo(b.Dir, b.Cache.SnapshotDir(source))))
}
