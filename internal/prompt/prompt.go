// Package prompt asks the user questions in the terminal.
package prompt

import (
	"errors"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
)

// ErrCancelled is returned when the user leaves a prompt without answering.
var ErrCancelled = errors.New("cancelled, nothing was changed")

// Option is one line of a checkbox list.
type Option struct {
	Value   string // Returned when the option is checked.
	Label   string // Shown to the user.
	Checked bool   // Initial state.
}

// Available reports whether a person can answer a prompt. Both ends must be
// terminals, so hooks, CI and scripts capturing the output never block.
func Available() bool {
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

// Checkboxes shows options under title and returns the checked values, in the
// order given. Checking nothing is a valid answer: an empty, non-nil slice.
func Checkboxes(title string, options []Option, opts ...tea.ProgramOption) ([]string, error) {
	final, err := tea.NewProgram(newModel(title, options), opts...).Run()
	if errors.Is(err, tea.ErrInterrupted) {
		return nil, ErrCancelled
	}
	if err != nil {
		return nil, fmt.Errorf("prompt: %w", err)
	}
	m := final.(model)
	if !m.confirmed {
		return nil, ErrCancelled
	}
	return m.checked(), nil
}

type model struct {
	title     string
	options   []Option
	cursor    int
	confirmed bool
	done      bool
}

func newModel(title string, options []Option) model {
	return model{title: title, options: append([]Option(nil), options...)}
}

func (m model) Init() tea.Cmd { return nil }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok || m.done {
		return m, nil
	}
	switch key.String() {
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, len(m.options)-1)
	case "space", "x":
		m.options[m.cursor].Checked = !m.options[m.cursor].Checked
	case "enter":
		m.confirmed, m.done = true, true
		return m, tea.Quit
	case "ctrl+c", "esc", "q":
		m.done = true
		return m, tea.Quit
	}
	return m, nil
}

func (m model) View() tea.View {
	if m.done {
		return tea.NewView("") // Leave no trace of the prompt behind.
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", m.title)
	for i, o := range m.options {
		cursor, box := " ", " "
		if i == m.cursor {
			cursor = ">"
		}
		if o.Checked {
			box = "x"
		}
		fmt.Fprintf(&b, "%s [%s] %s\n", cursor, box, o.Label)
	}
	b.WriteString("\n↑/↓ move • space select • enter confirm • esc cancel\n")
	return tea.NewView(b.String())
}

func (m model) checked() []string {
	values := []string{}
	for _, o := range m.options {
		if o.Checked {
			values = append(values, o.Value)
		}
	}
	return values
}
