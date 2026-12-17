package tui

import (
	"errors"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// field is a text input, or a choice when options is set.
type field struct {
	label    string
	hint     string
	input    textinput.Model
	options  []string
	choice   int
	required bool     // marked in the label
	cycle    []string // values that ctrl+n and ctrl+p step through
	showIf   func(f *form) bool
}

func textField(label, placeholder, value, hint string) *field {
	return &field{label: label, hint: hint, input: newInput(placeholder, value)}
}

func required(fd *field) *field {
	fd.required = true
	return fd
}

// title is the label as shown, with a mark on required fields.
func (fd *field) title() string {
	if fd.required {
		return fd.label + " *"
	}
	return fd.label
}

// fieldError is a validation error that belongs to one field. The form
// focuses that field and shows the message right under it.
type fieldError struct{ label, msg string }

func (e fieldError) Error() string { return e.msg }

func fieldErr(label, msg string) error { return fieldError{label: label, msg: msg} }

// choiceField selects value in options, keeping unknown values selectable.
func choiceField(label, value, hint string, options ...string) *field {
	f := &field{label: label, hint: hint, options: options}
	for i, o := range options {
		if o == value {
			f.choice = i
			return f
		}
	}
	if value != "" {
		f.options = append(f.options, value)
		f.choice = len(f.options) - 1
	}
	return f
}

type form struct {
	heading  string
	action   string // what submitting does, shown in the key hints
	fields   []*field
	focus    int
	err      error
	onSubmit func(m *model, f *form) (dialog, tea.Cmd, error)
}

func newForm(heading string, onSubmit func(m *model, f *form) (dialog, tea.Cmd, error), fields ...*field) *form {
	f := &form{heading: heading, action: "save", fields: fields, onSubmit: onSubmit}
	f.setFocus(0)
	return f
}

// value returns the trimmed value of the field with label.
func (f *form) value(label string) string {
	for _, fd := range f.fields {
		if fd.label != label {
			continue
		}
		if fd.options != nil {
			return fd.options[fd.choice]
		}
		return strings.TrimSpace(fd.input.Value())
	}
	return ""
}

func (f *form) visible(i int) bool {
	return f.fields[i].showIf == nil || f.fields[i].showIf(f)
}

func (f *form) setFocus(i int) {
	f.focus = i
	for j, fd := range f.fields {
		if fd.options != nil {
			continue
		}
		if j == i {
			fd.input.Focus()
		} else {
			fd.input.Blur()
		}
	}
}

// step moves focus to the next visible field in dir, and reports false at the edge.
func (f *form) step(dir int) bool {
	for i := f.focus + dir; i >= 0 && i < len(f.fields); i += dir {
		if f.visible(i) {
			f.setFocus(i)
			return true
		}
	}
	return false
}

func (f *form) title() string { return f.heading }

func (f *form) update(m *model, msg tea.KeyMsg) (dialog, tea.Cmd) {
	fd := f.fields[f.focus]
	switch {
	case key.Matches(msg, keyClose):
		return nil, nil
	case key.Matches(msg, keySubmit):
		return f.submit(m)
	case key.Matches(msg, keyEnter):
		if !f.step(1) {
			return f.submit(m)
		}
		return f, nil
	case key.Matches(msg, keyNext):
		f.step(1)
		return f, nil
	case key.Matches(msg, keyPrev):
		f.step(-1)
		return f, nil
	case fd.cycle != nil && key.Matches(msg, keyCycle, keyCycleB):
		step := 1
		if key.Matches(msg, keyCycleB) {
			step = -1
		}
		fd.input.SetValue(cycleValue(fd.cycle, strings.TrimSpace(fd.input.Value()), step))
		fd.input.CursorEnd()
		return f, nil
	case fd.options != nil && key.Matches(msg, keyFieldD):
		f.step(1)
		return f, nil
	case fd.options != nil && key.Matches(msg, keyFieldU):
		f.step(-1)
		return f, nil
	case fd.options != nil && key.Matches(msg, keyChoose):
		n := len(fd.options)
		if key.Matches(msg, keyLeft) {
			fd.choice = (fd.choice + n - 1) % n
		} else {
			fd.choice = (fd.choice + 1) % n
		}
		f.err = nil
		return f, nil
	case fd.options != nil:
		return f, nil
	}
	var cmd tea.Cmd
	before := fd.input.Value()
	fd.input, cmd = fd.input.Update(msg)
	if fd.input.Value() != before {
		f.err = nil // the user is fixing it
	}
	return f, cmd
}

func (f *form) submit(m *model) (dialog, tea.Cmd) {
	next, cmd, err := f.onSubmit(m, f)
	if err != nil {
		f.err = err
		var fe fieldError
		if errors.As(err, &fe) {
			for i, fd := range f.fields {
				if fd.label == fe.label && f.visible(i) {
					f.setFocus(i)
				}
			}
		}
		return f, nil
	}
	return next, cmd
}

func (f *form) view(m *model, w, h int) string {
	labelW := 0
	for _, fd := range f.fields {
		labelW = max(labelW, lipgloss.Width(fd.title()))
	}
	labelW += 3
	stacked := w-labelW < 24

	var fe fieldError
	inline := errors.As(f.err, &fe)

	var rows []string
	focusRow := 0
	shown := false
	for i, fd := range f.fields {
		if !f.visible(i) {
			continue
		}
		focused := i == f.focus
		if focused {
			focusRow = len(rows)
		}
		label := labelStyle.Render(fit(fd.title(), labelW))
		if focused {
			label = accentStyle.Render(fit(fd.title(), labelW))
		}
		inputW := min(w-labelW, 64)
		if stacked {
			inputW = w
		}
		value := fd.render(focused, inputW)
		if stacked {
			rows = append(rows, label, value)
		} else {
			rows = append(rows, label+value)
		}
		// A field's error sits right under the field.
		if inline && fe.label == fd.label {
			indent := labelW
			if stacked {
				indent = 0
			}
			rows = append(rows, strings.Repeat(" ", indent)+badStyle.Render(ansi.Truncate(fe.msg, max(w-indent, 1), "…")))
			if focused {
				focusRow = len(rows) - 1
			}
			shown = true
		}
	}

	// An error without a visible field shows under the form. The hint shows
	// when it fits.
	tail := ""
	if f.err != nil && !shown {
		tail = "\n\n" + badStyle.Width(w).Render(f.err.Error())
	}
	if hint := f.fields[f.focus].hint; hint != "" {
		withHint := "\n\n" + faintStyle.Width(w).Render(hint) + tail
		if len(rows)+lipgloss.Height(withHint)-1 <= h {
			tail = withHint
		}
	}

	// Scroll the fields so the focused one stays visible.
	room := max(h-lipgloss.Height(tail)+1, 1)
	if len(rows) > room {
		start := min(max(focusRow-room/2, 0), len(rows)-room)
		rows = rows[start : start+room]
	}
	return strings.Join(rows, "\n") + tail
}

func (fd *field) render(focused bool, w int) string {
	if fd.options == nil {
		return inputView(fd.input, w, focused)
	}
	if !focused {
		return textStyle.Render(fd.options[fd.choice])
	}
	return accentStyle.Render("‹ ") + textStyle.Render(fd.options[fd.choice]) + accentStyle.Render(" ›")
}

// cycleValue returns the value step places after current in values. A value
// that is not in the list starts from the first or last one.
func cycleValue(values []string, current string, step int) string {
	i := slices.Index(values, current)
	if i < 0 && step < 0 {
		i = 0
	}
	return values[(i+step+len(values))%len(values)]
}

// lastField reports whether no visible field follows the focused one.
func (f *form) lastField() bool {
	for i := f.focus + 1; i < len(f.fields); i++ {
		if f.visible(i) {
			return false
		}
	}
	return true
}

func (f *form) bindings() []key.Binding {
	enter := bind("enter", "next", "enter")
	if f.lastField() {
		enter = bind("enter", f.action, "enter")
	}
	b := []key.Binding{enter, bind("ctrl+s", f.action, "ctrl+s")}
	fd := f.fields[f.focus]
	if fd.options != nil {
		b = append(b, keyChoose)
	}
	if fd.cycle != nil {
		b = append(b, keyCycle)
	}
	return append(b, keyClose)
}
