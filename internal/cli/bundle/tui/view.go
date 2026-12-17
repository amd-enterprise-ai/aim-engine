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
	"fmt"
	"strings"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	aimv1alpha1 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha1"
	aimv1alpha2 "github.com/amd-enterprise-ai/aim-engine/api/v1alpha2"
	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/ui"
	"github.com/amd-enterprise-ai/aim-engine/internal/constants"
)

const (
	minWidth  = 60
	minHeight = 16
	// fieldNameWidth aligns the values in the details pane.
	fieldNameWidth = 15
)

func (m *model) View() tea.View {
	view := tea.NewView(m.render())
	view.AltScreen = true
	view.WindowTitle = "aimctl bundle ui · " + m.location.Dir
	return view
}

// layout splits the rows between the header, tabs and footer into the table,
// which gets what its rows need up to three fifths, and the bottom pane.
func (m *model) layout() (tableHeight, paneHeight int) {
	const headerLines, tabLines, footerLines, minTable = 2, 1, 2, 5
	available := max(2*minTable, m.height-headerLines-tabLines-footerLines)
	tableHeight = max(minTable, min(m.rowCount()+2, available*3/5))
	return tableHeight, available - tableHeight
}

func (m *model) paneHeight() int {
	_, height := m.layout()
	return height
}

func (m *model) render() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	if m.width < minWidth || m.height < minHeight {
		return fmt.Sprintf("The terminal is %dx%d; the bundle UI needs at least %dx%d.", m.width, m.height, minWidth, minHeight)
	}
	tableHeight, paneHeight := m.layout()
	lines := m.headerLines()
	lines = append(lines, m.tabLine())
	lines = append(lines, fit(flatten(m.tabLines(tableHeight)), tableHeight)...)
	lines = append(lines, fit(flatten(m.paneLines(paneHeight)), paneHeight)...)
	lines = append(lines, m.flashLine(), m.helpLine())
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.width, "…")
	}
	screen := strings.Join(lines, "\n")
	if m.dialog == nil {
		return screen
	}
	box := m.dialog.view(m.width)
	x := max(0, (m.width-lipgloss.Width(box))/2)
	y := max(0, (m.height-lipgloss.Height(box))/2)
	return lipgloss.NewCompositor(lipgloss.NewLayer(screen), lipgloss.NewLayer(box).X(x).Y(y).Z(1)).Render()
}

// fit pads or cuts lines to exactly height lines.
func fit(lines []string, height int) []string {
	if len(lines) > height {
		return lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return lines
}

func (m *model) spinner() string {
	frames := spinner.MiniDot.Frames
	return accentStyle.Render(frames[m.frame%len(frames)])
}

func (m *model) headerLines() []string {
	title := headingStyle.Render("aimctl bundle") + " " + boldStyle.Render(m.location.Dir) + mutedStyle.Render("  ·  ") + m.bundleSummary()
	status := m.hubStatus() + "    " + m.clusterStatus()
	return []string{title, status}
}

func (m *model) bundleSummary() string {
	switch {
	case m.bundle == nil:
		return m.spinner() + " reading"
	case m.bundle.lock == nil:
		return ui.Count(len(m.bundle.documents), "resource") + " · " + warningStyle.Render("not resolved yet")
	}
	rows := m.bundle.sourceRows()
	complete, unlocked := 0, 0
	var total int64
	for _, row := range rows {
		switch {
		case row.locked == nil:
			unlocked++
		case row.status.Complete():
			complete++
		}
		if row.locked != nil {
			total += row.locked.TotalBytes
		}
	}
	summary := fmt.Sprintf("%s · %s · %d/%d on disk", ui.Count(len(m.bundle.lock.Sources), "model source"), ui.FormatBytes(total), complete, len(m.bundle.lock.Sources))
	if unlocked > 0 {
		summary += " · " + warningStyle.Render(fmt.Sprintf("%d not in the lock file", unlocked))
	}
	return summary
}

func (m *model) hubStatus() string {
	switch {
	case m.hub.probing:
		return m.spinner() + mutedStyle.Render(" Hugging Face: checking")
	case m.hub.err != nil:
		return mutedStyle.Render("○ " + m.hub.host + " unreachable")
	}
	access := "anonymous"
	if m.hub.token {
		access = "token"
	}
	return successStyle.Render("●") + " " + m.hub.host + mutedStyle.Render(" · "+access)
}

func (m *model) clusterStatus() string {
	state := m.cluster
	switch {
	case state.connecting:
		return m.spinner() + mutedStyle.Render(" Cluster: connecting")
	case state.err != nil:
		return errorStyle.Render("○ No cluster: ") + mutedStyle.Render(state.err.Error())
	}
	status := successStyle.Render("●") + " " + state.cluster.ContextName + mutedStyle.Render(" · namespace ") + state.cluster.Namespace
	switch {
	case state.listing:
		status += " " + m.spinner()
	case state.listErr != nil:
		status += errorStyle.Render(" · cannot list AIMArtifacts")
	case state.listed:
		scope := "in all namespaces"
		if !state.allNamespaces {
			scope = "in " + state.cluster.Namespace
		}
		status += mutedStyle.Render(fmt.Sprintf(" · %s %s", ui.Count(len(state.artifacts), "AIMArtifact"), scope))
	}
	return status
}

func (m *model) tabLine() string {
	counts := [tabCount]string{"…", "…", "…"}
	if m.bundle != nil {
		counts[tabSources] = fmt.Sprint(len(m.sourceRows()))
		counts[tabResources] = fmt.Sprint(len(m.bundle.documents))
		if m.filtered() {
			counts[tabResources] = fmt.Sprintf("%d of %d", m.includedCount(allIndexes(m.bundle.documents)), len(m.bundle.documents))
		}
	}
	if m.cluster.listed {
		counts[tabCluster] = fmt.Sprint(len(m.cluster.artifacts))
	}
	var b strings.Builder
	for t := range tabCount {
		label := fmt.Sprintf("%d %s (%s)", t+1, tabTitles[t], counts[t])
		if t == m.tab {
			b.WriteString(activeTabStyle.Render(label))
		} else {
			b.WriteString(inactiveTabStyle.Render(label))
		}
		b.WriteString(" ")
	}
	return b.String()
}

func (m *model) tabLines(height int) []string {
	switch m.tab {
	case tabSources:
		return m.sourceTable(height)
	case tabResources:
		return m.resourceTable(height)
	default:
		return m.artifactTable(height)
	}
}

// message renders paragraphs in place of an empty table, wrapped to the
// screen.
func (m *model) message(paragraphs ...string) []string {
	out := []string{""}
	for _, paragraph := range paragraphs {
		for line := range strings.SplitSeq(ansi.Wrap(paragraph, max(20, m.width-3), ""), "\n") {
			out = append(out, "  "+line)
		}
	}
	return out
}

func (m *model) sourceTable(height int) []string {
	if m.bundle == nil {
		return m.message(m.spinner() + " Reading the bundle")
	}
	rows := m.sourceRows()
	if len(rows) == 0 {
		if m.filtered() {
			return m.message("The resources you included need no model sources.", mutedStyle.Render("The Resources tab shows which are left out; a includes them all."))
		}
		if len(m.bundle.documents) == 0 {
			return m.message("No AIM resources in the YAML files under "+m.location.Dir+".", mutedStyle.Render("Add AIMModel, AIMClusterModel, AIMClusterModelSource or profile YAMLs, then press r."))
		}
		return m.message("The resources declare no model sources aimctl can resolve.", mutedStyle.Render("The Resources tab shows why."))
	}
	cells := make([][]string, 0, len(rows))
	for _, row := range rows {
		mark := mutedStyle.Render("○")
		if m.selected[row.key] {
			mark = accentStyle.Render("●")
		}
		revision, files, size, disk := warningStyle.Render("not resolved"), mutedStyle.Render("—"), mutedStyle.Render("—"), mutedStyle.Render("—")
		if row.locked != nil {
			revision = shortRevision(row.locked.Revision)
			files = fmt.Sprintf("%d/%d", row.status.PresentFiles, len(row.locked.Files))
			size = ui.FormatBytes(row.locked.TotalBytes)
			disk = describeStatus(row.status)
		}
		cells = append(cells, []string{mark, row.name(), revision, files, size, disk, m.servedSummary(row)})
	}
	return renderTable([]string{"", "MODEL SOURCE", "REVISION", "FILES", "SIZE", "ON DISK", "IN CLUSTER"}, cells, m.cursor[tabSources], height, m.width)
}

func shortRevision(revision string) string {
	if len(revision) > 7 {
		return revision[:7]
	}
	return revision
}

func describeStatus(status aimbundle.SourceStatus) string {
	switch {
	case status.Complete():
		return successStyle.Render("✓ complete")
	case status.PresentBytes+status.PartialBytes == 0:
		return mutedStyle.Render("○ missing")
	default:
		done := float64(status.PresentBytes+status.PartialBytes) / float64(max(1, status.Source.TotalBytes))
		return warningStyle.Render(fmt.Sprintf("◐ %.0f%%", done*100))
	}
}

func (m *model) servedSummary(row sourceRow) string {
	if !m.cluster.listed || m.cluster.listErr != nil {
		return mutedStyle.Render("—")
	}
	served := servingNamespaces(m.cluster.artifacts, row.sourceURI(), row.downloadFilter())
	if len(served) == 0 {
		return mutedStyle.Render("not loaded")
	}
	parts := make([]string, 0, len(served))
	for _, entry := range served {
		if entry.ready != "" {
			parts = append(parts, successStyle.Render("✓ "+entry.namespace))
		} else {
			parts = append(parts, warningStyle.Render("✗ "+entry.namespace))
		}
	}
	return strings.Join(parts, " ")
}

func (m *model) resourceTable(height int) []string {
	if m.bundle == nil {
		return m.message(m.spinner() + " Reading the bundle")
	}
	if len(m.bundle.documents) == 0 {
		return m.message("No AIM resources in the YAML files under " + m.location.Dir + ".")
	}
	cells := make([][]string, 0, len(m.bundle.nodes))
	for _, node := range m.bundle.nodes {
		included := m.includedCount(node.documents)
		mark := mutedStyle.Render("○")
		switch {
		case included == len(node.documents):
			mark = accentStyle.Render("●")
		case included > 0:
			mark = accentStyle.Render("◐")
		}
		indent := strings.Repeat("  ", node.depth)
		if node.document < 0 {
			name := boldStyle.Render(node.name)
			if included == 0 {
				name = mutedStyle.Render(node.name)
			}
			cells = append(cells, []string{mark, indent + name, "", m.groupSources(node)})
			continue
		}
		document := m.bundle.documents[node.document]
		object := document.Object
		name := object.GetKind() + " " + object.GetName()
		if included == 0 {
			name = mutedStyle.Render(name)
		}
		if node.name != "" {
			name += "  " + mutedStyle.Render(node.name)
		}
		namespace := object.GetNamespace()
		if namespace == "" {
			namespace = mutedStyle.Render("—")
		}
		sources := m.resourceSources(document)
		if included == 0 {
			sources = mutedStyle.Render("left out")
		}
		cells = append(cells, []string{mark, indent + name, namespace, sources})
	}
	return renderTable([]string{"", "RESOURCE", "NAMESPACE", "MODEL SOURCES"}, cells, m.cursor[tabResources], height, m.width)
}

func allIndexes[T any](items []T) []int {
	indexes := make([]int, len(items))
	for i := range items {
		indexes[i] = i
	}
	return indexes
}

// groupSummary counts the model sources the included resources under a
// directory or file need, and those that are not resolved.
type groupSummary struct {
	sources          []aimbundle.Source
	pending, failing int
}

func (m *model) summarizeGroup(node resourceNode) groupSummary {
	var summary groupSummary
	seen := map[string]bool{}
	for _, i := range node.documents {
		if !m.included(i) {
			continue
		}
		document := m.bundle.documents[i]
		sources := m.sourcesOf(document)
		for _, source := range sources {
			if !seen[source.Key()] {
				seen[source.Key()] = true
				summary.sources = append(summary.sources, source)
			}
		}
		if issue, ok := m.issueOf(document); ok && len(sources) == 0 {
			if issue.NeedsRegistry {
				summary.pending++
			} else {
				summary.failing++
			}
		}
	}
	return summary
}

func (m *model) groupSources(node resourceNode) string {
	if m.includedCount(node.documents) == 0 {
		return mutedStyle.Render("left out")
	}
	summary := m.summarizeGroup(node)
	var parts []string
	if len(summary.sources) > 0 {
		parts = append(parts, ui.Count(len(summary.sources), "model source"))
	}
	if summary.pending > 0 {
		parts = append(parts, mutedStyle.Render(fmt.Sprintf("%d not resolved yet", summary.pending)))
	}
	if summary.failing > 0 {
		parts = append(parts, warningStyle.Render(fmt.Sprintf("⚠ %d cannot resolve", summary.failing)))
	}
	if len(parts) == 0 {
		return mutedStyle.Render("—")
	}
	return strings.Join(parts, mutedStyle.Render(" · "))
}

// sourcesOf returns the model sources the resolution attributes to document.
func (m *model) sourcesOf(document aimbundle.Document) []aimbundle.Source {
	if m.bundle.resolution == nil {
		return nil
	}
	ref := document.Ref()
	var sources []aimbundle.Source
	for _, source := range m.bundle.resolution.Sources {
		for _, requiredBy := range source.RequiredBy {
			if requiredBy == ref || strings.HasPrefix(requiredBy, ref+" (") {
				sources = append(sources, source)
				break
			}
		}
	}
	return sources
}

func (m *model) issueOf(document aimbundle.Document) (aimbundle.Issue, bool) {
	ref := document.Ref()
	for _, issue := range m.bundle.unresolved() {
		if issue.Resource == ref {
			return issue, true
		}
	}
	return aimbundle.Issue{}, false
}

func (m *model) resourceSources(document aimbundle.Document) string {
	sources := m.sourcesOf(document)
	issue, hasIssue := m.issueOf(document)
	switch {
	case hasIssue && issue.NeedsRegistry && len(sources) == 0:
		return mutedStyle.Render("not resolved yet: R")
	case hasIssue && len(sources) == 0:
		return warningStyle.Render("⚠ cannot resolve")
	case hasIssue:
		return fmt.Sprintf("%d ", len(sources)) + warningStyle.Render("⚠ partly")
	case len(sources) == 0:
		return mutedStyle.Render("—")
	case len(sources) == 1:
		return sources[0].SourceURI
	default:
		return fmt.Sprint(len(sources))
	}
}

func (m *model) artifactTable(height int) []string {
	state := m.cluster
	switch {
	case state.connecting:
		return m.message(m.spinner() + " Connecting to the cluster")
	case state.err != nil:
		return m.message("Not connected to a cluster: "+state.err.Error(),
			mutedStyle.Render("Pick one with --kubeconfig, --context and -n, then press r to try again."))
	case state.listing && !state.listed:
		return m.message(m.spinner() + " Listing AIMArtifacts")
	case state.listErr != nil:
		return m.message("Cannot list AIMArtifacts: "+state.listErr.Error(), mutedStyle.Render("Is AIM Engine installed? Press r to try again."))
	case len(state.artifacts) == 0:
		return m.message("No AIMArtifacts yet.", mutedStyle.Render("Load the bundle's model sources with L."))
	}
	cells := make([][]string, 0, len(state.artifacts))
	for i := range state.artifacts {
		artifact := &state.artifacts[i]
		bundle := mutedStyle.Render("—")
		if m.bundleSourceServedBy(artifact) != "" {
			bundle = accentStyle.Render("✓")
		}
		cells = append(cells, []string{
			artifact.Namespace, artifact.Name, artifact.Spec.SourceURI, describeArtifactStatus(artifact.Status.Status),
			artifact.Status.DisplaySize, artifactOrigin(artifact), bundle,
		})
	}
	return renderTable([]string{"NAMESPACE", "NAME", "MODEL SOURCE", "STATUS", "SIZE", "CREATED BY", "BUNDLE"}, cells, m.cursor[tabCluster], height, m.width)
}

func describeArtifactStatus(status constants.AIMStatus) string {
	switch status {
	case constants.AIMStatusReady:
		return successStyle.Render(string(status))
	case constants.AIMStatusFailed, constants.AIMStatusDegraded:
		return errorStyle.Render(string(status))
	case "":
		return mutedStyle.Render("no status")
	default:
		return warningStyle.Render(string(status))
	}
}

// bundleSourceServedBy returns the name of the bundle model source the
// artifact serves, if any.
func (m *model) bundleSourceServedBy(artifact *aimv1alpha2.AIMArtifact) string {
	if m.bundle == nil {
		return ""
	}
	for _, row := range m.bundle.sourceRows() {
		for _, served := range servingNamespaces([]aimv1alpha2.AIMArtifact{*artifact}, row.sourceURI(), row.downloadFilter()) {
			if served.namespace == artifact.Namespace {
				return row.name()
			}
		}
	}
	return ""
}

// renderTable renders a header and rows with aligned columns that fit in
// width, scrolled so the cursor row is visible and marked. When the columns
// are too wide, the widest ones are cut first.
func renderTable(header []string, rows [][]string, cursor, height, width int) []string {
	widths := make([]int, len(header))
	for _, row := range append([][]string{header}, rows...) {
		for i, cell := range row {
			widths[i] = max(widths[i], lipgloss.Width(cell))
		}
	}
	const gap, prefix, minColumn = 2, 2, 8
	total := prefix + gap*(len(widths)-1)
	for _, w := range widths {
		total += w
	}
	for total > width {
		widest := 0
		for i, w := range widths {
			if w > widths[widest] {
				widest = i
			}
		}
		if widths[widest] <= minColumn {
			break
		}
		widths[widest]--
		total--
	}
	format := func(row []string) string {
		var b strings.Builder
		for i, cell := range row {
			if lipgloss.Width(cell) > widths[i] {
				cell = ansi.Truncate(cell, widths[i], "…")
			}
			b.WriteString(cell)
			if i < len(row)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-lipgloss.Width(cell)+gap))
			}
		}
		return b.String()
	}
	visible := max(1, height-1)
	offset := max(0, cursor-visible+1)
	lines := []string{"  " + mutedStyle.Render(format(header))}
	for i := offset; i < len(rows) && i < offset+visible; i++ {
		prefix := "  "
		if i == cursor {
			prefix = accentStyle.Render("› ")
		}
		lines = append(lines, prefix+format(rows[i]))
	}
	return lines
}

// rule is the title line of the bottom pane.
func (m *model) rule(title, hint string) string {
	left := mutedStyle.Render("── ") + boldStyle.Render(title) + " "
	right := ""
	if hint != "" {
		right = " " + hint
	}
	fill := max(0, m.width-lipgloss.Width(left)-lipgloss.Width(right))
	return left + mutedStyle.Render(strings.Repeat("─", fill)) + right
}

func (m *model) paneLines(height int) []string {
	switch {
	case m.fullHelp:
		return append([]string{m.rule("Keys", mutedStyle.Render("? or esc closes"))}, m.fullHelpLines()...)
	case m.paneActivity:
		return m.activityLines(height)
	default:
		return append([]string{m.rule("Details", mutedStyle.Render("tab shows the activity"))}, m.detailLines()...)
	}
}

func (m *model) activityLines(height int) []string {
	body := max(1, height-1)
	all := m.activity.snapshot(m.frame)
	scroll := min(m.activityScroll, max(0, len(all)-body))
	hint := mutedStyle.Render("tab shows the details")
	switch {
	case m.job != nil:
		hint = m.spinner() + " " + m.job.title + mutedStyle.Render(" · esc cancels")
	case scroll > 0:
		hint = mutedStyle.Render(fmt.Sprintf("scrolled up %d lines · pgdn scrolls down", scroll))
	}
	lines := []string{m.rule("Activity", hint)}
	if len(all) == 0 {
		return append(lines, m.message(mutedStyle.Render("Nothing has run yet. Each action runs the bundle command of the same name and shows its output here."))...)
	}
	end := len(all) - scroll
	return append(lines, all[max(0, end-body):end]...)
}

// field renders a name and its value, wrapped to the pane with the value's
// continuation lines aligned.
func (m *model) field(name, value string) string {
	const indent = 2 + fieldNameWidth
	lines := strings.Split(ansi.Wrap(value, max(20, m.width-indent-1), ""), "\n")
	for i := 1; i < len(lines); i++ {
		lines[i] = strings.Repeat(" ", indent) + lines[i]
	}
	return "  " + mutedStyle.Render(fmt.Sprintf("%-*s", fieldNameWidth, name)) + strings.Join(lines, "\n")
}

// flatten splits lines that hold several lines.
func flatten(lines []string) []string {
	var out []string
	for _, line := range lines {
		out = append(out, strings.Split(line, "\n")...)
	}
	return out
}

func (m *model) detailLines() []string {
	var lines []string
	switch m.tab {
	case tabSources:
		lines = m.sourceDetails()
	case tabResources:
		lines = m.resourceDetails()
	default:
		lines = m.artifactDetails()
	}
	if m.bundle != nil {
		for _, problem := range m.bundle.problems {
			lines = append(lines, "", "  "+errorStyle.Render("✗ "+problem))
		}
	}
	return lines
}

func (m *model) sourceDetails() []string {
	if m.bundle == nil {
		return nil
	}
	rows := m.sourceRows()
	if len(rows) == 0 {
		return m.unresolvedNote()
	}
	row := rows[m.cursor[tabSources]]
	lines := []string{"  " + boldStyle.Render(row.name())}
	lines = append(lines, m.field("Source URI", row.sourceURI()))
	if row.locked == nil {
		lines = append(lines, m.field("Revision", warningStyle.Render("not in the lock file yet: press R to resolve the bundle")))
	} else {
		locked := row.locked
		lines = append(lines,
			m.field("Revision", locked.Revision),
			m.field("Files", fmt.Sprintf("%s, %s: %s", ui.Count(len(locked.Files), "file"), ui.FormatBytes(locked.TotalBytes), describeLockedFiles(locked))),
			m.field("On disk", m.describeDisk(row)),
		)
	}
	lines = append(lines, m.field("Required by", strings.Join(row.requiredBy(), ", ")))
	lines = append(lines, m.field("In cluster", m.describeServed(row)))
	return append(lines, m.unresolvedNote()...)
}

func (m *model) describeDisk(row sourceRow) string {
	status := row.status
	switch {
	case status.Complete():
		return successStyle.Render("✓ complete") + " in " + m.location.Describe(*row.locked)
	case status.PresentBytes+status.PartialBytes == 0:
		return mutedStyle.Render("○ missing") + ": F fetches it"
	default:
		return warningStyle.Render(fmt.Sprintf("◐ %s missing", ui.FormatBytes(status.MissingBytes()))) + ": F continues the download"
	}
}

func (m *model) describeServed(row sourceRow) string {
	switch {
	case m.cluster.err != nil || m.cluster.cluster == nil:
		return mutedStyle.Render("no cluster")
	case !m.cluster.listed:
		return mutedStyle.Render("checking")
	}
	served := servingNamespaces(m.cluster.artifacts, row.sourceURI(), row.downloadFilter())
	if len(served) == 0 {
		return mutedStyle.Render("no AIMArtifact serves it yet: L loads it")
	}
	parts := make([]string, 0, len(served))
	for _, entry := range served {
		if entry.ready != "" {
			parts = append(parts, successStyle.Render("✓ ")+entry.namespace+" by "+entry.ready)
		} else {
			parts = append(parts, warningStyle.Render("✗ ")+entry.namespace+mutedStyle.Render(fmt.Sprintf(" (%s)", orNone(string(entry.status)))))
		}
	}
	return strings.Join(parts, "; ")
}

func orNone(status string) string {
	if status == "" {
		return "no status"
	}
	return status
}

// describeFilter describes the files a filter selects. A missing filter
// stands for the runtime config's or the downloader's default, an empty one
// for every file.
func describeFilter(filter *aimv1alpha1.AIMDownloadFilter) string {
	if filter == nil {
		return "the default download filter"
	}
	if len(filter.Include) == 0 && len(filter.Exclude) == 0 {
		return "every file"
	}
	var parts []string
	if len(filter.Include) > 0 {
		parts = append(parts, "include "+strings.Join(filter.Include, " "))
	}
	if len(filter.Exclude) > 0 {
		parts = append(parts, "exclude "+strings.Join(filter.Exclude, " "))
	}
	return strings.Join(parts, ", ")
}

// describeLockedFiles says which filter selected a locked source's files: its
// own, or the default the bundle resolved for it.
func describeLockedFiles(source *aimbundle.LockedSource) string {
	effective := source.FileFilter
	if effective == nil {
		effective = &aimv1alpha1.AIMDownloadFilter{}
	}
	if source.DownloadFilter == nil {
		return describeFilter(effective) + ", the default download filter"
	}
	return describeFilter(effective)
}

func (m *model) unresolvedNote() []string {
	refs := map[string]bool{}
	for _, document := range m.includedDocuments() {
		refs[document.Ref()] = true
	}
	var issues []aimbundle.Issue
	for _, issue := range m.bundle.unresolved() {
		if refs[issue.Resource] {
			issues = append(issues, issue)
		}
	}
	if len(issues) == 0 {
		return nil
	}
	return []string{"", "  " + warningStyle.Render(fmt.Sprintf("⚠ %s could not be resolved into model sources; the Resources tab shows why", ui.Count(len(issues), "resource")))}
}

func (m *model) resourceDetails() []string {
	if m.bundle == nil || len(m.bundle.nodes) == 0 {
		return nil
	}
	node := m.bundle.nodes[m.cursor[tabResources]]
	if node.document < 0 {
		return m.groupDetails(node)
	}
	document := m.bundle.documents[node.document]
	lines := []string{"  " + boldStyle.Render(document.Ref()), m.field("File", document.Path)}
	if !m.included(node.document) {
		lines = append(lines, m.field("Left out", "the Model sources tab and A skip it · space includes it"))
	}
	for i, image := range m.bundle.imagesOf(document) {
		name := ""
		if i == 0 {
			name = "Images"
		}
		lines = append(lines, m.field(name, image.Image+mutedStyle.Render(fmt.Sprintf(" · %s · %s",
			shortDigest(image.Digest), ui.Count(len(image.Profiles), "profile")))))
	}
	sources := m.sourcesOf(document)
	for i, source := range sources {
		name := ""
		if i == 0 {
			name = "Model sources"
		}
		lines = append(lines, m.field(name, source.SourceURI+mutedStyle.Render(" · "+describeFilter(source.DownloadFilter))))
	}
	issue, hasIssue := m.issueOf(document)
	switch {
	case hasIssue && issue.NeedsRegistry:
		lines = append(lines, m.field("Not resolved", issue.Reason+mutedStyle.Render(" · R resolves it")))
	case hasIssue:
		lines = append(lines, m.field("Not resolved", warningStyle.Render(issue.Reason)))
	}
	if len(sources) == 0 && !hasIssue {
		lines = append(lines, m.field("Model sources", mutedStyle.Render("none; applied with the others")))
	}
	return lines
}

func (m *model) groupDetails(node resourceNode) []string {
	included := m.includedCount(node.documents)
	lines := []string{"  " + boldStyle.Render(node.path)}
	value := fmt.Sprintf("%s, all included", ui.Count(len(node.documents), "resource"))
	switch {
	case included == 0:
		value = fmt.Sprintf("%s, all left out · space includes them", ui.Count(len(node.documents), "resource"))
	case included < len(node.documents):
		value = fmt.Sprintf("%s, %d included · space includes all of them", ui.Count(len(node.documents), "resource"), included)
	}
	lines = append(lines, m.field("Resources", value))
	summary := m.summarizeGroup(node)
	for i, source := range summary.sources {
		name := ""
		if i == 0 {
			name = "Model sources"
		}
		lines = append(lines, m.field(name, source.SourceURI+mutedStyle.Render(" · "+describeFilter(source.DownloadFilter))))
	}
	if summary.pending+summary.failing > 0 {
		lines = append(lines, m.field("Not resolved", fmt.Sprintf("%s; their rows show why", ui.Count(summary.pending+summary.failing, "resource"))))
	}
	return lines
}

func (m *model) artifactDetails() []string {
	if len(m.cluster.artifacts) == 0 {
		return nil
	}
	artifact := &m.cluster.artifacts[m.cursor[tabCluster]]
	status := artifact.Status
	lines := []string{
		"  " + boldStyle.Render(artifact.Namespace+"/"+artifact.Name),
		m.field("Model source", artifact.Spec.SourceURI+mutedStyle.Render(" · "+describeFilter(artifact.Spec.DownloadFilter))),
		m.field("Status", describeArtifactStatus(status.Status)+mutedStyle.Render(" · mode "+orNone(string(status.Mode)))),
		m.field("Cache PVC", fmt.Sprintf("%s, %s allocated, %s of model files", orNone(status.PersistentVolumeClaim), status.AllocatedSize.String(), orNone(status.DisplaySize))),
		m.field("Created by", artifactOrigin(artifact)),
	}
	if status.LastUsed != nil {
		lines = append(lines, m.field("Last used", status.LastUsed.Format("2006-01-02 15:04")))
	}
	if name := m.bundleSourceServedBy(artifact); name != "" {
		lines = append(lines, m.field("Bundle", "serves "+name))
	}
	for i, condition := range status.Conditions {
		name := ""
		if i == 0 {
			name = "Conditions"
		}
		value := fmt.Sprintf("%s=%s %s", condition.Type, condition.Status, mutedStyle.Render(condition.Reason))
		if condition.Message != "" {
			value += mutedStyle.Render(": " + condition.Message)
		}
		lines = append(lines, m.field(name, value))
	}
	return lines
}

func (m *model) flashLine() string {
	if m.flash != "" {
		if m.flashErr {
			return errorStyle.Render("✗ ") + m.flash
		}
		return successStyle.Render("✓ ") + m.flash
	}
	switch m.tab {
	case tabSources:
		if len(m.selected) > 0 {
			return mutedStyle.Render(fmt.Sprintf("%d selected: F, V and L act on them · a clears the selection", len(m.selected)))
		}
		if m.filtered() {
			return mutedStyle.Render("Nothing selected: F, V and L act on every model source the included resources need · space selects")
		}
		return mutedStyle.Render("Nothing selected: F, V and L act on every model source · space selects")
	case tabResources:
		if m.bundle == nil {
			return ""
		}
		total := len(m.bundle.documents)
		if m.filtered() {
			return mutedStyle.Render(fmt.Sprintf("%d of %d resources included: A applies them, the Model sources tab lists what they need · a includes all",
				m.includedCount(allIndexes(m.bundle.documents)), total))
		}
		return mutedStyle.Render(fmt.Sprintf("All %d resources included: A applies them, the Model sources tab lists what they need · space leaves one or a folder out", total))
	default:
		return mutedStyle.Render("r refreshes · BUNDLE marks the AIMArtifacts that serve a model source of the bundle")
	}
}

type binding struct{ key, desc string }

func (m *model) helpLine() string {
	var bindings []binding
	if m.job != nil {
		bindings = append(bindings, binding{"esc", "cancel"})
	}
	var shifted []binding
	switch m.tab {
	case tabSources:
		bindings = append(bindings, binding{"space", "select"})
		shifted = []binding{{"R", "resolve"}, {"F", "fetch"}, {"V", "verify"}, {"L", "load"}}
	case tabResources:
		bindings = append(bindings, binding{"space", "include"})
		shifted = []binding{{"R", "resolve"}, {"A", "apply"}}
	default:
		bindings = append(bindings, binding{"r", "refresh"})
		shifted = []binding{{"L", "load"}}
	}
	render := func(bindings []binding) string {
		parts := make([]string, 0, len(bindings))
		for _, b := range bindings {
			parts = append(parts, boldStyle.Render(b.key)+" "+mutedStyle.Render(b.desc))
		}
		return strings.Join(parts, mutedStyle.Render(" · "))
	}
	rest := []binding{{"←/→", "tabs"}, {"tab", "details/activity"}, {"?", "all keys"}, {"q", "quit"}}
	separator := mutedStyle.Render(" │ ")
	return render(bindings) + separator + mutedStyle.Render("with Shift: ") + render(shifted) + separator + render(rest)
}

func (m *model) fullHelpLines() []string {
	groups := []struct {
		title    string
		bindings []binding
	}{
		{"Move", []binding{
			{"↑/↓ j/k", "move"},
			{"g/G", "first/last"},
			{"←/→ 1-3", "switch tabs"},
			{"tab", "details or activity"},
			{"pgup/pgdn", "scroll the activity"},
		}},
		{"Choose", []binding{
			{"space", "include or leave out a resource or folder; select a model source"},
			{"a", "include all or none; select all or none"},
		}},
		{"With network", []binding{
			{"R", "resolve: pin the model sources of every resource in the lock file"},
			{"U", "resolve at the latest revisions"},
			{"F", "fetch the files of the selected or listed model sources"},
		}},
		{"Air-gapped", []binding{
			{"V", "verify the files against the lock file"},
			{"A", "apply the included resources to the cluster"},
			{"L", "load the selected or listed model sources into namespaces"},
		}},
		{"Other", []binding{
			{"r", "refresh"},
			{"esc", "cancel the running action"},
			{"q", "quit"},
		}},
	}
	lines := []string{"  " + mutedStyle.Render("Capital letters are Shift and the letter: R is Shift+R.")}
	for _, group := range groups {
		lines = append(lines, "  "+headingStyle.Render(group.title))
		for _, b := range group.bindings {
			lines = append(lines, fmt.Sprintf("    %s %s", boldStyle.Render(fmt.Sprintf("%-10s", b.key)), b.desc))
		}
	}
	return lines
}
