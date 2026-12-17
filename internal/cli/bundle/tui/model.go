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
	"time"

	tea "charm.land/bubbletea/v2"

	aimbundle "github.com/amd-enterprise-ai/aim-engine/internal/bundle"
	"github.com/amd-enterprise-ai/aim-engine/internal/cli/kube"
)

type tab int

const (
	tabResources tab = iota
	tabSources
	tabCluster
	tabCount
)

var tabTitles = [tabCount]string{"Resources", "Model sources", "Cluster"}

const (
	tickInterval = 100 * time.Millisecond
	// bundleRefreshTicks spaces the rereads of the bundle directory while a
	// job runs, so the table follows a download.
	bundleRefreshTicks = 10
)

type tickMsg struct{}

func tickCmd() tea.Cmd {
	return tea.Tick(tickInterval, func(time.Time) tea.Msg { return tickMsg{} })
}

type model struct {
	ctx      context.Context
	flags    kube.Flags
	location aimbundle.Bundle

	width, height int
	frame         int
	ticking       bool

	tab    tab
	cursor [tabCount]int
	// excluded holds the documentKey of the resources left out.
	excluded map[string]bool
	// selected holds the keys of the selected model sources.
	selected map[string]bool

	bundle  *bundleState
	cluster clusterState
	hub     hubState

	activity *activity
	job      *job
	// paneActivity shows the activity in the bottom pane instead of details.
	paneActivity bool
	// activityScroll is how many lines the activity is scrolled up from its
	// end.
	activityScroll int

	dialog   *form
	flash    string
	flashErr bool
	fullHelp bool
	quitting bool
}

func newModel(ctx context.Context, flags *kube.Flags, location aimbundle.Bundle) *model {
	return &model{
		ctx:      ctx,
		flags:    *flags,
		location: location,
		excluded: map[string]bool{},
		selected: map[string]bool{},
		activity: &activity{},
		cluster:  clusterState{connecting: true},
		hub:      hubState{probing: true},
	}
}

func (m *model) Init() tea.Cmd {
	return tea.Batch(loadBundleCmd(m.location), connectCmd(m.flags), probeHubCmd(m.ctx), m.ensureTick())
}

// busy reports whether something runs in the background, so spinners must
// keep turning.
func (m *model) busy() bool {
	return m.job != nil || m.bundle == nil || m.cluster.connecting || m.cluster.listing || m.hub.probing
}

func (m *model) ensureTick() tea.Cmd {
	if m.ticking {
		return nil
	}
	m.ticking = true
	return tickCmd()
}

func (m *model) setFlash(text string, isErr bool) {
	m.flash, m.flashErr = text, isErr
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.activity.setWidth(msg.Width - 2)
		return m, nil

	case tickMsg:
		m.frame++
		if !m.busy() {
			m.ticking = false
			return m, nil
		}
		if m.job != nil && m.frame%bundleRefreshTicks == 0 {
			return m, tea.Batch(tickCmd(), loadBundleCmd(m.location))
		}
		return m, tickCmd()

	case bundleLoadedMsg:
		m.bundle = msg.state
		m.pruneSelection()
		m.clampCursors()
		return m, nil

	case connectedMsg:
		m.cluster.connecting = false
		m.cluster.cluster, m.cluster.err = msg.cluster, msg.err
		if msg.err != nil {
			return m, nil
		}
		return m, m.refreshCluster()

	case artifactsMsg:
		m.cluster.listing = false
		m.cluster.listed = true
		m.cluster.artifacts, m.cluster.allNamespaces, m.cluster.listErr = msg.artifacts, msg.allNamespaces, msg.err
		m.cluster.listedAt = time.Now()
		m.clampCursors()
		return m, nil

	case hubProbedMsg:
		m.hub = hubState{probed: true, host: msg.host, token: msg.token, err: msg.err}
		return m, nil

	case jobDoneMsg:
		touchesCluster := m.job != nil && m.job.touchesCluster
		m.job = nil
		if m.quitting {
			return m, tea.Quit
		}
		switch {
		case msg.canceled:
			m.setFlash(msg.title+" canceled", true)
		case msg.err != nil:
			m.setFlash(msg.title+" failed; the activity pane shows why", true)
		default:
			m.setFlash(msg.title+" finished", false)
		}
		cmds := []tea.Cmd{loadBundleCmd(m.location)}
		if touchesCluster {
			cmds = append(cmds, m.refreshCluster())
		}
		return m, tea.Batch(cmds...)
	}

	if m.dialog != nil {
		open := m.dialog
		closed, cmd := open.update(m, msg)
		if closed && m.dialog == open {
			m.dialog = nil
		}
		return m, cmd
	}
	if press, ok := msg.(tea.KeyPressMsg); ok {
		return m, m.handleKey(press)
	}
	return m, nil
}

func (m *model) handleKey(press tea.KeyPressMsg) tea.Cmd {
	m.flash = ""
	switch press.String() {
	case "ctrl+c", "q":
		return m.quit()
	case "?":
		m.fullHelp = !m.fullHelp
	case "esc":
		switch {
		case m.fullHelp:
			m.fullHelp = false
		case m.job != nil:
			m.confirmCancel()
		}
	case "right":
		m.tab = (m.tab + 1) % tabCount
	case "left":
		m.tab = (m.tab + tabCount - 1) % tabCount
	case "1", "2", "3":
		m.tab = tab(press.String()[0] - '1')
	case "up", "k":
		m.moveCursor(-1)
	case "down", "j":
		m.moveCursor(1)
	case "home", "g":
		m.moveCursor(-m.rowCount())
	case "end", "G":
		m.moveCursor(m.rowCount())
	case "pgup":
		m.paneActivity = true
		m.activityScroll += max(1, m.paneHeight()/2)
	case "pgdown":
		m.activityScroll = max(0, m.activityScroll-max(1, m.paneHeight()/2))
	case "tab":
		m.paneActivity = !m.paneActivity
		m.activityScroll = 0
	case "space", " ":
		m.toggleSelection()
	case "a":
		m.toggleAll()
	case "r":
		return m.refresh()
	case "R":
		return m.resolve(false)
	case "U":
		return m.resolve(true)
	case "F":
		return m.fetch()
	case "V":
		return m.verify()
	case "A":
		return m.apply()
	case "L":
		return m.load()
	}
	return nil
}

func (m *model) rowCount() int {
	switch m.tab {
	case tabSources:
		return len(m.sourceRows())
	case tabResources:
		if m.bundle == nil {
			return 0
		}
		return len(m.bundle.nodes)
	default:
		return len(m.cluster.artifacts)
	}
}

func (m *model) moveCursor(delta int) {
	m.cursor[m.tab] = max(0, min(m.rowCount()-1, m.cursor[m.tab]+delta))
}

func (m *model) clampCursors() {
	current := m.tab
	for t := range tabCount {
		m.tab = t
		m.moveCursor(0)
	}
	m.tab = current
}

func (m *model) toggleSelection() {
	if m.bundle == nil {
		return
	}
	if m.tab == tabResources {
		m.toggleIncluded()
		return
	}
	if m.tab != tabSources {
		return
	}
	rows := m.sourceRows()
	if len(rows) == 0 {
		return
	}
	key := rows[m.cursor[tabSources]].key
	if m.selected[key] {
		delete(m.selected, key)
	} else {
		m.selected[key] = true
	}
	m.moveCursor(1)
}

func (m *model) toggleAll() {
	if m.bundle == nil {
		return
	}
	if m.tab == tabResources {
		m.toggleAllIncluded()
		return
	}
	if m.tab != tabSources {
		return
	}
	rows := m.sourceRows()
	if len(m.selected) == len(rows) {
		m.selected = map[string]bool{}
		return
	}
	for _, row := range rows {
		m.selected[row.key] = true
	}
}

// pruneSelection forgets selected sources the bundle no longer has, or that
// only resources left out need.
func (m *model) pruneSelection() {
	present := map[string]bool{}
	for _, row := range m.sourceRows() {
		present[row.key] = true
	}
	for key := range m.selected {
		if !present[key] {
			delete(m.selected, key)
		}
	}
}

// refresh rereads the bundle directory and the cluster.
func (m *model) refresh() tea.Cmd {
	m.hub.probing = true
	return tea.Batch(loadBundleCmd(m.location), m.refreshCluster(), probeHubCmd(m.ctx), m.ensureTick())
}

func (m *model) refreshCluster() tea.Cmd {
	if m.cluster.cluster == nil {
		if m.cluster.connecting {
			return nil
		}
		m.cluster.connecting = true
		return tea.Batch(connectCmd(m.flags), m.ensureTick())
	}
	if m.cluster.listing {
		return nil
	}
	m.cluster.listing = true
	return tea.Batch(listArtifactsCmd(m.ctx, m.cluster.cluster), m.ensureTick())
}

func (m *model) quit() tea.Cmd {
	if m.job == nil {
		return tea.Quit
	}
	running := m.job
	m.dialog = &form{
		title:  "Quit?",
		intro:  []string{running.title + " is still running. Quitting cancels it; rerun it later to continue where it stopped."},
		action: "cancel it and quit",
		submit: func(m *model, _ *form) (tea.Cmd, error) {
			m.quitting = true
			running.cancel()
			return nil, nil
		},
	}
	return nil
}

func (m *model) confirmCancel() {
	running := m.job
	m.dialog = &form{
		title:  "Cancel " + running.title + "?",
		intro:  []string{"It stops where it is. Rerun it to continue: finished files and artifacts are kept."},
		action: "cancel it",
		submit: func(*model, *form) (tea.Cmd, error) {
			running.cancel()
			return nil, nil
		},
	}
}
