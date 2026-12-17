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
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	bundlecli "github.com/amd-enterprise-ai/aim-engine/internal/cli/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
)

const loadAdoptionTimeout = 3 * time.Minute

// blockedByJob reports, and tells the user, that a job is already running.
func (m *model) blockedByJob() bool {
	if m.job == nil {
		return false
	}
	m.setFlash(m.job.title+" is running; wait for it, or press esc to cancel it", true)
	return true
}

func (m *model) run(title string, touchesCluster bool, flags kube.Flags, fn jobFunc) tea.Cmd {
	running, wait := startJob(m.ctx, m.activity, flags, title, fn)
	running.touchesCluster = touchesCluster
	m.job = running
	m.paneActivity = true
	m.activityScroll = 0
	return tea.Batch(wait, m.ensureTick())
}

// targetSources returns the locked sources an action applies to: the
// selected ones, or all of those the included resources need when none is
// selected.
func (m *model) targetSources() ([]aimbundle.LockedSource, error) {
	if m.bundle == nil || m.bundle.lock == nil {
		return nil, errors.New("the bundle has no lock file yet: press R to resolve it")
	}
	if len(m.selected) == 0 && !m.filtered() {
		if len(m.bundle.lock.Sources) == 0 {
			return nil, errors.New("the lock file has no model sources")
		}
		return m.bundle.lock.Sources, nil
	}
	var sources []aimbundle.LockedSource
	for _, row := range m.sourceRows() {
		if len(m.selected) == 0 {
			if row.locked != nil {
				sources = append(sources, *row.locked)
			}
			continue
		}
		if !m.selected[row.key] {
			continue
		}
		if row.locked == nil {
			return nil, fmt.Errorf("%s is not in the lock file yet: press R to resolve the bundle", row.name())
		}
		sources = append(sources, *row.locked)
	}
	if len(sources) == 0 {
		return nil, errors.New("the included resources need no model source of the lock file")
	}
	return sources, nil
}

// targetNames are the names to pass to a bundle command for sources: none
// when every source is targeted, so the command takes them all.
func (m *model) targetNames(sources []aimbundle.LockedSource) []string {
	if len(m.selected) == 0 && !m.filtered() {
		return nil
	}
	names := make([]string, 0, len(sources))
	for _, source := range sources {
		names = append(names, source.Name())
	}
	return names
}

func describeSources(sources []aimbundle.LockedSource) string {
	if len(sources) == 1 {
		return sources[0].Name()
	}
	return ui.Count(len(sources), "model source")
}

func (m *model) resolve(update bool) tea.Cmd {
	if m.blockedByJob() {
		return nil
	}
	location := m.location
	start := func() tea.Cmd {
		title := "Resolve"
		if update {
			title = "Resolve at the latest revisions"
		}
		return m.run(title, false, m.flags, func(ctx context.Context, f *cmdutil.Factory) error {
			return bundlecli.RunResolve(ctx, f, location, bundlecli.ResolveOptions{Update: update})
		})
	}
	if !update || m.bundle == nil || m.bundle.lock == nil {
		return start()
	}
	m.dialog = &form{
		title: "Resolve at the latest revisions?",
		intro: []string{"Pins every model source at its latest revision instead of the pinned one. " +
			"Files fetched for a revision that changed are downloaded again."},
		action: "resolve",
		submit: func(*model, *form) (tea.Cmd, error) { return start(), nil },
	}
	return nil
}

func (m *model) fetch() tea.Cmd {
	if m.blockedByJob() {
		return nil
	}
	sources, err := m.targetSources()
	if err != nil {
		m.setFlash(err.Error(), true)
		return nil
	}
	location, names := m.location, m.targetNames(sources)
	return m.run("Fetch "+describeSources(sources), false, m.flags, func(ctx context.Context, f *cmdutil.Factory) error {
		return bundlecli.RunFetch(ctx, f, location, names, bundlecli.FetchOptions{Parallel: bundlecli.DefaultParallel})
	})
}

func (m *model) verify() tea.Cmd {
	if m.blockedByJob() {
		return nil
	}
	sources, err := m.targetSources()
	if err != nil {
		m.setFlash(err.Error(), true)
		return nil
	}
	location, names := m.location, m.targetNames(sources)
	return m.run("Verify "+describeSources(sources), false, m.flags, func(ctx context.Context, f *cmdutil.Factory) error {
		return bundlecli.RunVerify(ctx, f, location, names, bundlecli.VerifyOptions{Parallel: bundlecli.DefaultParallel})
	})
}

// currentNamespace is the namespace the cluster connection uses, or the one
// the flags name before it is connected.
func (m *model) currentNamespace() string {
	if m.cluster.cluster != nil {
		return m.cluster.cluster.Namespace
	}
	return m.flags.Namespace
}

func (m *model) contextName() string {
	switch {
	case m.cluster.cluster != nil:
		return m.cluster.cluster.ContextName
	case m.flags.Context != "":
		return m.flags.Context
	default:
		return "the current kubeconfig context"
	}
}

func (m *model) apply() tea.Cmd {
	if m.blockedByJob() {
		return nil
	}
	if m.bundle == nil || len(m.bundle.documents) == 0 {
		m.setFlash("The bundle has no resources to apply", true)
		return nil
	}
	documents := m.includedDocuments()
	if len(documents) == 0 {
		m.setFlash("Every resource is left out: include some in the Resources tab with space", true)
		return nil
	}
	resources := ui.Count(len(documents), "resource")
	var include func(aimbundle.Document) bool
	if m.filtered() {
		resources = fmt.Sprintf("%d of the bundle's %s", len(documents), ui.Count(len(m.bundle.documents), "resource"))
		keys := map[string]bool{}
		for _, document := range documents {
			keys[documentKey(document)] = true
		}
		include = func(document aimbundle.Document) bool { return keys[documentKey(document)] }
	}
	location := m.location
	m.dialog = &form{
		title: "Apply the bundle's resources",
		intro: []string{fmt.Sprintf("Creates or updates %s in %s with server-side apply.",
			resources, boldStyle.Render(m.contextName()))},
		fields: []*field{
			textField("Namespace for namespaced resources that name none", m.currentNamespace(), "namespace"),
			textField("Registry rewrites, FROM=TO separated by commas", "", "docker.io=registry.internal:5000"),
			toggleField("Dry run: only validate with the API server", false),
		},
		action: "apply",
		submit: func(m *model, f *form) (tea.Cmd, error) {
			namespace := f.value(0)
			if namespace == "" {
				return nil, errors.New("name the namespace for namespaced resources")
			}
			var rewrites []aimbundle.RegistryRewrite
			for _, value := range splitList(f.value(1)) {
				rewrite, err := aimbundle.ParseRegistryRewrite(value)
				if err != nil {
					return nil, err
				}
				rewrites = append(rewrites, rewrite)
			}
			dryRun := f.fields[2].on
			flags := m.flags
			flags.Namespace = namespace
			title := "Apply"
			if dryRun {
				title = "Apply (dry run)"
			}
			return m.run(title, !dryRun, flags, func(ctx context.Context, f *cmdutil.Factory) error {
				return bundlecli.RunApply(ctx, f, location, bundlecli.ApplyOptions{Rewrites: rewrites, DryRun: dryRun, Include: include})
			}), nil
		},
	}
	return m.dialog.focusField(0)
}

func (m *model) load() tea.Cmd {
	if m.blockedByJob() {
		return nil
	}
	sources, err := m.targetSources()
	if err != nil {
		m.setFlash(err.Error(), true)
		return nil
	}
	var total int64
	for _, source := range sources {
		if status := m.bundle.statuses[source.Key()]; !status.Complete() {
			m.setFlash(fmt.Sprintf("%s is missing %s in the bundle: fetch it first", source.Name(), ui.FormatBytes(status.MissingBytes())), true)
			return nil
		}
		total += source.TotalBytes
	}
	location, names := m.location, m.targetNames(sources)
	m.dialog = &form{
		title: "Load into the cluster",
		intro: []string{fmt.Sprintf("Sideloads %s, %s, into each namespace in %s as AIMArtifacts. "+
			"A source that a Ready AIMArtifact already serves in a namespace is skipped there.",
			describeSources(sources), ui.FormatBytes(total), boldStyle.Render(m.contextName()))},
		fields: []*field{
			textField("Namespaces, separated by commas", m.currentNamespace(), "namespace"),
			textField("Upload pod image", "", "the artifact downloader image of the AIMRuntimeConfig"),
			toggleField("Delete files an interrupted load left in a cache PVC", false),
		},
		action: "load",
		submit: func(m *model, f *form) (tea.Cmd, error) {
			namespaces := splitList(f.value(0))
			if len(namespaces) == 0 {
				return nil, errors.New("name at least one namespace")
			}
			opts := bundlecli.LoadOptions{
				Namespaces: namespaces,
				Image:      f.value(1),
				Clean:      f.fields[2].on,
				Timeout:    loadAdoptionTimeout,
			}
			title := fmt.Sprintf("Load %s into %s", describeSources(sources), strings.Join(namespaces, ", "))
			return m.run(title, true, m.flags, func(ctx context.Context, f *cmdutil.Factory) error {
				return bundlecli.RunLoad(ctx, f, location, names, opts)
			}), nil
		},
	}
	return m.dialog.focusField(0)
}

// splitList splits a list separated by commas or spaces, dropping empty and
// repeated entries.
func splitList(value string) []string {
	seen := map[string]bool{}
	var items []string
	for _, item := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if !seen[item] {
			seen[item] = true
			items = append(items, item)
		}
	}
	return items
}
