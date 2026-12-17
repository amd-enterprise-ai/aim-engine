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
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const dialogMaxWidth = 72

// field is a text input or, when isToggle is set, an on/off choice.
type field struct {
	label    string
	input    textinput.Model
	isToggle bool
	on       bool
}

func textField(label, value, placeholder string) *field {
	input := textinput.New()
	input.SetValue(value)
	input.Placeholder = placeholder
	input.Prompt = "› "
	return &field{label: label, input: input}
}

func toggleField(label string, on bool) *field {
	return &field{label: label, isToggle: true, on: on}
}

// form is a modal dialog: a description, fields, and an action that runs on
// enter. Without fields it is a yes/no confirmation.
type form struct {
	title  string
	intro  []string
	fields []*field
	focus  int
	err    string
	// action names what enter does, such as "Load".
	action string
	// submit runs the action. An error keeps the dialog open and shows the
	// error in it.
	submit func(m *model, f *form) (tea.Cmd, error)
}

func (f *form) value(i int) string {
	return strings.TrimSpace(f.fields[i].input.Value())
}

func (f *form) focusField(i int) tea.Cmd {
	f.focus = i
	var cmd tea.Cmd
	for j, field := range f.fields {
		if field.isToggle {
			continue
		}
		if j == i {
			cmd = field.input.Focus()
		} else {
			field.input.Blur()
		}
	}
	return cmd
}

// update handles a message while the dialog is open. closed reports that the
// dialog is done, after its action ran or was canceled.
func (f *form) update(m *model, msg tea.Msg) (closed bool, cmd tea.Cmd) {
	press, isKey := msg.(tea.KeyPressMsg)
	if !isKey {
		if len(f.fields) > 0 && !f.fields[f.focus].isToggle {
			f.fields[f.focus].input, cmd = f.fields[f.focus].input.Update(msg)
		}
		return false, cmd
	}
	switch press.String() {
	case "esc":
		return true, nil
	case "enter":
		cmd, err := f.submit(m, f)
		if err != nil {
			f.err = err.Error()
			return false, nil
		}
		return true, cmd
	}
	if len(f.fields) == 0 {
		switch press.String() {
		case "y", "Y":
			cmd, err := f.submit(m, f)
			if err != nil {
				f.err = err.Error()
				return false, nil
			}
			return true, cmd
		case "n", "N", "q":
			return true, nil
		}
		return false, nil
	}
	switch press.String() {
	case "tab", "down":
		return false, f.focusField((f.focus + 1) % len(f.fields))
	case "shift+tab", "up":
		return false, f.focusField((f.focus + len(f.fields) - 1) % len(f.fields))
	}
	current := f.fields[f.focus]
	if current.isToggle {
		if s := press.String(); s == "space" || s == " " || s == "x" {
			current.on = !current.on
		}
		return false, nil
	}
	f.err = ""
	current.input, cmd = current.input.Update(msg)
	return false, cmd
}

func (f *form) view(width int) string {
	boxWidth := min(dialogMaxWidth, width-4)
	inner := boxWidth - 4
	var b strings.Builder
	b.WriteString(headingStyle.Render(f.title))
	b.WriteString("\n")
	for _, line := range f.intro {
		b.WriteString("\n")
		b.WriteString(lipgloss.NewStyle().Width(inner).Render(line))
	}
	if len(f.intro) > 0 {
		b.WriteString("\n")
	}
	for i, field := range f.fields {
		b.WriteString("\n")
		focused := i == f.focus
		label := field.label
		if focused {
			label = accentStyle.Render(label)
		} else {
			label = mutedStyle.Render(label)
		}
		if field.isToggle {
			box := "[ ]"
			if field.on {
				box = "[x]"
			}
			marker := "  "
			if focused {
				marker = accentStyle.Render("› ")
			}
			b.WriteString(marker + box + " " + label)
			b.WriteString("\n")
			continue
		}
		field.input.SetWidth(inner - 2)
		b.WriteString(label + "\n" + field.input.View() + "\n")
	}
	if f.err != "" {
		b.WriteString("\n")
		b.WriteString(lipgloss.NewStyle().Width(inner).Render(errorStyle.Render("✗ " + f.err)))
		b.WriteString("\n")
	}
	b.WriteString("\n")
	if len(f.fields) == 0 {
		b.WriteString(mutedStyle.Render("y/enter " + f.action + " · n/esc go back"))
	} else {
		b.WriteString(mutedStyle.Render("enter " + f.action + " · tab next field · space toggle · esc go back"))
	}
	return dialogStyle.Width(boxWidth).Render(b.String())
}
