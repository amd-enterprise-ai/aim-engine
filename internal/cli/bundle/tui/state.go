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

package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
	"github.com/amd-enterprise-ai/aim-engine/internal/sideload"
)

const (
	hubProbeTimeout   = 5 * time.Second
	clusterReadTimout = 30 * time.Second
)

// bundleState is what the bundle directory holds: its resources, the model
// sources they need, the lock file and the files on disk.
type bundleState struct {
	documents []aimbundle.Document
	// nodes are the rows of the Resources tab.
	nodes      []resourceNode
	resolution *aimbundle.Resolution
	lock       *aimbundle.Lock
	statuses   map[string]aimbundle.SourceStatus
	// problems are errors reading the YAML files or the lock file.
	problems []string
}

// sourceRow is a model source as the Sources tab shows it: from the lock file,
// from the resources only (not resolved yet), or both.
type sourceRow struct {
	key      string
	locked   *aimbundle.LockedSource
	resolved *aimbundle.Source
	status   aimbundle.SourceStatus
}

func (r sourceRow) name() string {
	if r.locked != nil {
		return r.locked.Name()
	}
	if r.resolved.ModelID != "" {
		return r.resolved.ModelID
	}
	return r.resolved.SourceURI
}

func (r sourceRow) sourceURI() string {
	if r.locked != nil {
		return r.locked.SourceURI
	}
	return r.resolved.SourceURI
}

func (r sourceRow) downloadFilter() *aimv1alpha1.AIMDownloadFilter {
	if r.locked != nil {
		return r.locked.DownloadFilter
	}
	return r.resolved.DownloadFilter
}

func (r sourceRow) requiredBy() []string {
	if r.resolved != nil {
		return r.resolved.RequiredBy
	}
	return r.locked.RequiredBy
}

type bundleLoadedMsg struct{ state *bundleState }

func loadBundleCmd(location aimbundle.Bundle) tea.Cmd {
	return func() tea.Msg { return bundleLoadedMsg{readBundle(location)} }
}

func readBundle(location aimbundle.Bundle) *bundleState {
	state := &bundleState{statuses: map[string]aimbundle.SourceStatus{}}
	documents, err := aimbundle.LoadDocuments(location)
	if err != nil {
		state.problems = append(state.problems, err.Error())
	}
	state.documents = documents
	state.nodes = buildTree(documents)
	if _, err := os.Stat(filepath.Join(location.Dir, aimbundle.LockFileName)); !errors.Is(err, os.ErrNotExist) {
		lock, err := aimbundle.ReadLock(location.Dir)
		if err != nil {
			state.problems = append(state.problems, err.Error())
		}
		state.lock = lock
	}
	if len(documents) > 0 {
		resolution, err := aimbundle.Resolve(context.Background(), documents, &aimbundle.ImageLookup{Lock: state.lock, Store: location.Cache, Offline: true})
		if err != nil {
			state.problems = append(state.problems, err.Error())
		}
		state.resolution = resolution
	}
	if state.lock != nil {
		for _, source := range state.lock.Sources {
			state.statuses[source.Key()] = aimbundle.Status(location.Cache, source)
		}
	}
	return state
}

// sourceRows lists the locked sources in lock order, then the sources the
// resources need that the lock does not have yet.
func (s *bundleState) sourceRows() []sourceRow {
	resolved := map[string]*aimbundle.Source{}
	var order []string
	if s.resolution != nil {
		for i := range s.resolution.Sources {
			key := s.resolution.Sources[i].Key()
			resolved[key] = &s.resolution.Sources[i]
			order = append(order, key)
		}
	}
	var rows []sourceRow
	locked := map[string]bool{}
	if s.lock != nil {
		for i := range s.lock.Sources {
			source := &s.lock.Sources[i]
			key := source.Key()
			locked[key] = true
			rows = append(rows, sourceRow{key: key, locked: source, resolved: resolved[key], status: s.statuses[key]})
		}
	}
	for _, key := range order {
		if !locked[key] {
			rows = append(rows, sourceRow{key: key, resolved: resolved[key]})
		}
	}
	return rows
}

// imagesOf returns the AIM images whose profiles the resolution read for a
// resource: the image of an image model, or the images an
// AIMClusterModelSource selects.
func (s *bundleState) imagesOf(document aimbundle.Document) []aimbundle.LockedImage {
	if s.resolution == nil {
		return nil
	}
	var names []string
	switch document.Object.GetKind() {
	case "AIMModel", "AIMClusterModel":
		image, _, _ := unstructured.NestedString(document.Object.Object, "spec", "image")
		names = append(names, image)
	case "AIMClusterModelSource":
		for _, list := range s.resolution.ImageLists {
			if list.Source == document.Object.GetName() {
				names = append(names, list.Images...)
			}
		}
	}
	var images []aimbundle.LockedImage
	for _, image := range s.resolution.Images {
		if slices.Contains(names, image.Image) {
			images = append(images, image)
		}
	}
	return images
}

func shortDigest(digest string) string {
	algorithm, hex, ok := strings.Cut(digest, ":")
	if !ok || len(hex) <= 12 {
		return digest
	}
	return algorithm + ":" + hex[:12]
}

// unresolved returns the resources whose model sources aimctl cannot know,
// from the current resources rather than the lock file. The bundle is read
// offline, so an image the last resolve failed to read would only show as
// not read yet; the lock file's reason replaces it while it names the same
// image.
func (s *bundleState) unresolved() []aimbundle.Issue {
	if s.resolution != nil {
		issues := slices.Clone(s.resolution.Unresolved)
		if s.lock == nil {
			return issues
		}
		for i, issue := range issues {
			if !issue.NeedsRegistry {
				continue
			}
			for _, locked := range s.lock.Unresolved {
				if locked.Resource == issue.Resource && locked.Image == issue.Image && !locked.NeedsRegistry {
					issues[i] = locked
					break
				}
			}
		}
		return issues
	}
	if s.lock != nil {
		return s.lock.Unresolved
	}
	return nil
}

// clusterState is the connection to the cluster and what it was last seen to
// hold.
type clusterState struct {
	connecting bool
	cluster    *kube.Cluster
	err        error

	listing       bool
	listed        bool
	artifacts     []aimv1alpha2.AIMArtifact
	allNamespaces bool
	listErr       error
	listedAt      time.Time
}

type connectedMsg struct {
	cluster *kube.Cluster
	err     error
}

func connectCmd(flags kube.Flags) tea.Cmd {
	return func() tea.Msg {
		cluster, err := flags.Connect()
		return connectedMsg{cluster: cluster, err: err}
	}
}

type artifactsMsg struct {
	artifacts     []aimv1alpha2.AIMArtifact
	allNamespaces bool
	err           error
}

func listArtifactsCmd(ctx context.Context, cluster *kube.Cluster) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, clusterReadTimout)
		defer cancel()
		artifacts, all, err := sideload.ListArtifacts(ctx, cluster.Client, cluster.Namespace)
		sort.Slice(artifacts, func(i, j int) bool {
			if artifacts[i].Namespace != artifacts[j].Namespace {
				return artifacts[i].Namespace < artifacts[j].Namespace
			}
			return artifacts[i].Name < artifacts[j].Name
		})
		return artifactsMsg{artifacts: artifacts, allNamespaces: all, err: err}
	}
}

// hubState is whether the Hugging Face Hub, or the HF_ENDPOINT mirror,
// answers, which tells the network side from the air-gapped side.
type hubState struct {
	probing bool
	probed  bool
	host    string
	token   bool
	err     error
}

type hubProbedMsg struct {
	host  string
	token bool
	err   error
}

func probeHubCmd(ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		hub := aimbundle.NewHub()
		ctx, cancel := context.WithTimeout(ctx, hubProbeTimeout)
		defer cancel()
		return hubProbedMsg{host: hub.Host(), token: hub.HasToken(), err: hub.Reachable(ctx)}
	}
}

// servedIn is a namespace with artifacts that serve a model source.
type servedIn struct {
	namespace string
	// ready is the name of a Ready artifact that serves it, if any.
	ready string
	// status is the best status of the artifacts that serve it.
	status constants.AIMStatus
}

// servingNamespaces returns, per namespace, how the artifacts serve the model
// source with sourceURI and filter.
func servingNamespaces(artifacts []aimv1alpha2.AIMArtifact, sourceURI string, filter *aimv1alpha1.AIMDownloadFilter) []servedIn {
	byNamespace := map[string]*servedIn{}
	var order []string
	for i := range artifacts {
		artifact := &artifacts[i]
		if !sideload.Serves(artifact, sourceURI, filter) {
			continue
		}
		entry, ok := byNamespace[artifact.Namespace]
		if !ok {
			entry = &servedIn{namespace: artifact.Namespace, status: artifact.Status.Status}
			byNamespace[artifact.Namespace] = entry
			order = append(order, artifact.Namespace)
		}
		if artifact.Status.Status == constants.AIMStatusReady && entry.ready == "" {
			entry.ready = artifact.Name
			entry.status = constants.AIMStatusReady
		}
	}
	served := make([]servedIn, 0, len(order))
	for _, namespace := range order {
		served = append(served, *byNamespace[namespace])
	}
	return served
}

// profileCacheLabel names the AIMProfileCache that had the controller create
// an artifact.
const profileCacheLabel = constants.AimLabelDomain + "/profile-cache.name"

// artifactOrigin says who created an artifact: aimctl, the controller for a
// profile cache, or a user.
func artifactOrigin(artifact *aimv1alpha2.AIMArtifact) string {
	if artifact.Annotations[sideload.AnnotationSideloadedBy] != "" {
		return "aimctl"
	}
	if cache := artifact.Labels[profileCacheLabel]; cache != "" {
		return "AIMProfileCache " + cache
	}
	if manager := artifact.Labels[constants.LabelK8sManagedBy]; manager != "" {
		return manager
	}
	for _, owner := range artifact.OwnerReferences {
		return fmt.Sprintf("%s %s", owner.Kind, owner.Name)
	}
	return "user"
}
