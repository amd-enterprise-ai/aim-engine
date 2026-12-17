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
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/cmdutil"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
)

const testModels = `apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMModel
metadata:
  name: small
spec:
  modelId: org/small
---
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMModel
metadata:
  name: large
spec:
  modelId: org/large
---
apiVersion: aim.eai.amd.com/v1alpha2
kind: AIMClusterModel
metadata:
  name: from-image
spec:
  image: docker.io/amdenterpriseai/aim-example:1.0
`

// writeBundle writes a bundle whose lock file pins org/small only, with its
// one file in the cache.
func writeBundle(t *testing.T) aimbundle.Bundle {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "models.yaml"), []byte(testModels), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := &aimbundle.Lock{
		APIVersion: "aimctl.eai.amd.com/v1alpha1",
		Kind:       "BundleLock",
		Sources: []aimbundle.LockedSource{{
			ModelID:    "org/small",
			SourceURI:  "hf://org/small",
			Revision:   "0123456789abcdef",
			TotalBytes: 5,
			Files:      []aimbundle.LockedFile{{Path: "config.json", Size: 5}},
			RequiredBy: []string{"AIMModel small"},
		}},
	}
	if err := aimbundle.WriteLock(root, lock); err != nil {
		t.Fatal(err)
	}
	location := aimbundle.Open(root, "")
	blob := location.Cache.BlobPath(lock.Sources[0], lock.Sources[0].Files[0])
	if err := os.MkdirAll(filepath.Dir(blob), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blob, []byte("{}\n\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return location
}

func newTestModel(t *testing.T, location aimbundle.Bundle) *model {
	t.Helper()
	m := newModel(context.Background(), &kube.Flags{Namespace: "team-a"}, location)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(bundleLoadedMsg{readBundle(location)})
	m.Update(connectedMsg{err: errors.New("no cluster in tests")})
	m.Update(hubProbedMsg{host: "huggingface.co", err: errors.New("offline")})
	return m
}

const (
	keyEsc   = "esc"
	keyEnter = "enter"
	keyTab   = "tab"
	keyDown  = "down"
	keySpace = "space"
)

var namedKeys = map[string]tea.KeyPressMsg{
	keyEsc:   {Code: tea.KeyEscape},
	keyEnter: {Code: tea.KeyEnter},
	keyTab:   {Code: tea.KeyTab},
	keyDown:  {Code: tea.KeyDown},
	keySpace: {Code: tea.KeySpace, Text: " "},
}

// press sends key presses: named keys, or single characters.
func press(m *model, keys ...string) {
	for _, k := range keys {
		msg, named := namedKeys[k]
		if !named {
			msg = tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		}
		m.Update(msg)
	}
}

func TestSourceRowsListLockedSourcesThenUnresolvedOnes(t *testing.T) {
	m := newTestModel(t, writeBundle(t))
	rows := m.bundle.sourceRows()
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	if rows[0].name() != "org/small" || rows[0].locked == nil || !rows[0].status.Complete() {
		t.Errorf("first row = %s, locked %v, complete %v", rows[0].name(), rows[0].locked != nil, rows[0].status.Complete())
	}
	if rows[1].name() != "org/large" || rows[1].locked != nil {
		t.Errorf("second row = %s, locked %v; want org/large, not locked", rows[1].name(), rows[1].locked != nil)
	}
	issues := m.bundle.unresolved()
	if len(issues) != 1 || issues[0].Resource != "AIMClusterModel from-image" || !issues[0].NeedsRegistry {
		t.Fatalf("unresolved = %+v; want the image model, waiting for registry access", issues)
	}
	for _, document := range m.bundle.documents {
		if document.Ref() == issues[0].Resource {
			if cell := ansi.Strip(m.resourceSources(document)); cell != "not resolved yet: R" {
				t.Errorf("model sources of an image model before resolving = %q, want it to point at R", cell)
			}
		}
	}
}

func TestUnresolvedKeepsTheLastResolveFailureForTheSameImage(t *testing.T) {
	for _, tc := range []struct {
		image, want string
	}{
		{"docker.io/amdenterpriseai/aim-example:1.0", "⚠ cannot resolve"},
		{"docker.io/amdenterpriseai/aim-example:0.9", "not resolved yet: R"},
	} {
		location := writeBundle(t)
		lock, err := aimbundle.ReadLock(location.Dir)
		if err != nil {
			t.Fatal(err)
		}
		lock.Unresolved = []aimbundle.Issue{{
			Resource: "AIMClusterModel from-image",
			Reason:   "runs image " + tc.image + ", which could not be read: MANIFEST_UNKNOWN",
			Image:    tc.image,
		}}
		if err := aimbundle.WriteLock(location.Dir, lock); err != nil {
			t.Fatal(err)
		}
		m := newTestModel(t, location)
		for _, document := range m.bundle.documents {
			if document.Ref() != "AIMClusterModel from-image" {
				continue
			}
			if cell := ansi.Strip(m.resourceSources(document)); cell != tc.want {
				t.Errorf("lock failed to read %s: model sources = %q, want %q", tc.image, cell, tc.want)
			}
		}
	}
}

func TestActionsTargetTheSelectionOrEverySource(t *testing.T) {
	m := newTestModel(t, writeBundle(t))

	sources, err := m.targetSources()
	if err != nil || len(sources) != 1 || m.targetNames(sources) != nil {
		t.Fatalf("without a selection: sources %v, names %v, err %v; want the locked source, no names", sources, m.targetNames(sources), err)
	}

	press(m, "2", keyDown, keySpace)
	if _, err := m.targetSources(); err == nil || !strings.Contains(err.Error(), "org/large is not in the lock file") {
		t.Errorf("selecting an unresolved source: err = %v", err)
	}

	press(m, "a", "a", "g", keySpace)
	sources, err = m.targetSources()
	if err != nil || !slices.Equal(m.targetNames(sources), []string{"org/small"}) {
		t.Errorf("selecting org/small: names %v, err %v", m.targetNames(sources), err)
	}
}

func TestResourcesTabShowsDirectoriesFilesAndResources(t *testing.T) {
	location := writeBundle(t)
	if err := os.MkdirAll(filepath.Join(location.Dir, "extra"), 0o755); err != nil {
		t.Fatal(err)
	}
	one := "apiVersion: aim.eai.amd.com/v1alpha2\nkind: AIMModel\nmetadata:\n  name: one\nspec:\n  modelId: org/one\n"
	if err := os.WriteFile(filepath.Join(location.Dir, "extra", "one.yaml"), []byte(one), 0o644); err != nil {
		t.Fatal(err)
	}
	m := newTestModel(t, location)
	var got []string
	for _, node := range m.bundle.nodes {
		row := strings.Repeat("  ", node.depth) + node.name
		if node.document >= 0 {
			row = strings.TrimSpace(row + " " + m.bundle.documents[node.document].Ref())
			row = strings.Repeat("  ", node.depth) + row
		}
		got = append(got, row+fmt.Sprintf(" [%d]", len(node.documents)))
	}
	want := []string{
		"extra/ [1]",
		"  one.yaml AIMModel one [1]",
		"models.yaml [3]",
		"  AIMModel small [1]",
		"  AIMModel large [1]",
		"  AIMClusterModel from-image [1]",
	}
	if !slices.Equal(got, want) {
		t.Errorf("tree =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestLeavingResourcesOutScopesModelSourcesAndActions(t *testing.T) {
	m := newTestModel(t, writeBundle(t))
	names := func() []string {
		var names []string
		for _, row := range m.sourceRows() {
			names = append(names, row.name())
		}
		return names
	}

	press(m, keyDown, keySpace)
	if !slices.Equal(names(), []string{"org/large"}) {
		t.Errorf("with small left out, model sources = %v, want org/large", names())
	}
	if _, err := m.targetSources(); err == nil {
		t.Error("the included resources need no locked source, yet an action has targets")
	}

	press(m, "a", "a")
	if len(m.sourceRows()) != 0 || len(m.includedDocuments()) != 0 {
		t.Fatalf("a twice left %d resources and %d model sources; want everything left out", len(m.includedDocuments()), len(m.sourceRows()))
	}
	press(m, "g", keyDown, keySpace)
	sources, err := m.targetSources()
	if err != nil || !slices.Equal(m.targetNames(sources), []string{"org/small"}) {
		t.Errorf("with only small included: names %v, err %v; want org/small by name", m.targetNames(sources), err)
	}
	press(m, "A")
	if m.dialog == nil || !strings.Contains(strings.Join(m.dialog.intro, " "), "1 of the bundle's 3 resources") {
		t.Fatalf("apply dialog = %+v, want it to apply 1 of 3 resources", m.dialog)
	}
	press(m, keyEsc)

	press(m, "g", keySpace)
	if m.filtered() {
		t.Error("space on a partly included file left resources out; want all of them included")
	}
}

func TestLoadRefusesSourcesMissingFromTheBundle(t *testing.T) {
	location := writeBundle(t)
	if err := os.RemoveAll(location.Cache.Root); err != nil {
		t.Fatal(err)
	}
	m := newTestModel(t, location)
	press(m, "L")
	if m.dialog != nil || !m.flashErr || !strings.Contains(m.flash, "fetch it first") {
		t.Errorf("dialog %v, flash %q; want no dialog and a fetch hint", m.dialog != nil, m.flash)
	}
}

func TestApplyDialogRejectsAMalformedRewrite(t *testing.T) {
	m := newTestModel(t, writeBundle(t))
	press(m, "A")
	if m.dialog == nil {
		t.Fatal("A opened no dialog")
	}
	press(m, keyTab)
	for _, r := range "registry.internal" {
		press(m, string(r))
	}
	press(m, keyEnter)
	if m.dialog == nil || m.dialog.err == "" || m.job != nil {
		t.Fatalf("dialog open %v, error %q, job %v; want the dialog open with an error and no job", m.dialog != nil, m.dialog.err, m.job)
	}
	press(m, keyEsc)
	if m.dialog != nil {
		t.Error("esc left the dialog open")
	}
}

func TestRenderBeforeTheBundleIsRead(t *testing.T) {
	m := newModel(context.Background(), &kube.Flags{}, writeBundle(t))
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	for _, keys := range [][]string{nil, {"2"}, {"3"}, {"?"}} {
		press(m, keys...)
		if screen := ansi.Strip(m.render()); !strings.Contains(screen, "Reading the bundle") && keys == nil {
			t.Errorf("first screen does not say the bundle is being read:\n%s", screen)
		}
	}
}

func TestRenderFillsTheScreenExactly(t *testing.T) {
	m := newTestModel(t, writeBundle(t))
	for _, keys := range [][]string{nil, {"2"}, {"3"}, {"1", "A"}, {keyEsc, "?"}} {
		press(m, keys...)
		lines := strings.Split(m.render(), "\n")
		if len(lines) != m.height {
			t.Errorf("after %v: %d lines, want %d", keys, len(lines), m.height)
		}
		for i, line := range lines {
			if w := lipgloss.Width(line); w > m.width {
				t.Errorf("after %v: line %d is %d wide, more than %d: %q", keys, i, w, m.width, ansi.Strip(line))
			}
		}
	}
	screen := ansi.Strip(m.render())
	for _, want := range []string{"org/small", "org/large", "not resolved", "huggingface.co unreachable", "No cluster"} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen does not show %q", want)
		}
	}
}

func TestRenderTableCutsTheWidestColumnsAndFollowsTheCursor(t *testing.T) {
	rows := [][]string{
		{"a", strings.Repeat("x", 80), "ok"},
		{"b", "short", "ok"},
		{"c", "short", "ok"},
	}
	lines := renderTable([]string{"ID", "NAME", "STATE"}, rows, 2, 3, 40)
	if len(lines) != 3 {
		t.Fatalf("got %d lines, want a header and 2 rows", len(lines))
	}
	for _, line := range lines {
		if w := lipgloss.Width(line); w > 40 {
			t.Errorf("line %q is %d wide", ansi.Strip(line), w)
		}
	}
	if last := ansi.Strip(lines[2]); !strings.HasPrefix(last, "› c") {
		t.Errorf("last line = %q, want the cursor row c", last)
	}
}

func TestServingNamespacesPrefersReadyArtifacts(t *testing.T) {
	artifact := func(namespace, name string, status constants.AIMStatus, filter *aimv1alpha1.AIMDownloadFilter) aimv1alpha2.AIMArtifact {
		a := aimv1alpha2.AIMArtifact{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}}
		a.Spec.SourceURI = "hf://org/small"
		a.Spec.DownloadFilter = filter
		a.Status.Status = status
		return a
	}
	artifacts := []aimv1alpha2.AIMArtifact{
		artifact("team-a", "failed", constants.AIMStatusFailed, nil),
		artifact("team-a", "ready", constants.AIMStatusReady, nil),
		artifact("team-b", "pending", constants.AIMStatusPending, nil),
		artifact("team-c", "other-files", constants.AIMStatusReady, &aimv1alpha1.AIMDownloadFilter{Include: []string{"*.gguf"}}),
	}
	served := servingNamespaces(artifacts, "hf://org/small", nil)
	if len(served) != 2 {
		t.Fatalf("served = %+v, want team-a and team-b", served)
	}
	if served[0].namespace != "team-a" || served[0].ready != "ready" {
		t.Errorf("team-a = %+v, want served by the Ready artifact", served[0])
	}
	if served[1].namespace != "team-b" || served[1].ready != "" || served[1].status != constants.AIMStatusPending {
		t.Errorf("team-b = %+v, want pending and not Ready", served[1])
	}
}

func TestJobsShowTheirOutputAndReportCancellation(t *testing.T) {
	out := &activity{width: 80}
	_, wait := startJob(context.Background(), out, kube.Flags{}, "Copy", func(ctx context.Context, f *cmdutil.Factory) error {
		return f.Console.Step(ctx, "Copying", func(context.Context, ui.StepUpdate) (string, error) {
			return "Copied", nil
		})
	})
	if done := wait().(jobDoneMsg); done.err != nil || done.canceled {
		t.Fatalf("job ended with %+v", done)
	}
	if text := ansi.Strip(strings.Join(out.snapshot(0), "\n")); !strings.Contains(text, "▸ Copy") || !strings.Contains(text, "✓ Copied") {
		t.Errorf("activity = %q", text)
	}

	running, wait := startJob(context.Background(), out, kube.Flags{}, "Wait", func(ctx context.Context, _ *cmdutil.Factory) error {
		<-ctx.Done()
		return ctx.Err()
	})
	running.cancel()
	if done := wait().(jobDoneMsg); !done.canceled {
		t.Errorf("canceled job ended with %+v", done)
	}
	if text := ansi.Strip(strings.Join(out.snapshot(0), "\n")); !strings.Contains(text, "Canceled") {
		t.Errorf("activity after cancel = %q", text)
	}
}

func TestSplitListDropsEmptyAndRepeatedEntries(t *testing.T) {
	if got := splitList(" team-a, team-b team-a,,"); !slices.Equal(got, []string{"team-a", "team-b"}) {
		t.Errorf("splitList = %q", got)
	}
}
