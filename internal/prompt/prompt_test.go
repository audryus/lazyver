package prompt

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// TestCheckboxes types keys into the real program, as a user would.
func TestCheckboxes(t *testing.T) {
	const down, up = "\x1b[B", "\x1b[A"
	for name, tc := range map[string]struct {
		keys string
		want []string
		err  error
	}{
		"keep defaults":      {"\r", []string{"a", "b"}, nil},
		"uncheck second":     {down + " \r", []string{"a"}, nil},
		"stays on the list":  {up + down + down + down + " \r", []string{"a"}, nil},
		"back to the first":  {"jk \r", []string{"b"}, nil},
		"nothing checked":    {" " + down + " \r", []string{}, nil},
		"cancel with q":      {"q", nil, ErrCancelled},
		"cancel with ctrl+c": {"\x03", nil, ErrCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			options := []Option{{"a", "First", true}, {"b", "Second", true}}
			got, err := Checkboxes("Pick", options,
				tea.WithInput(strings.NewReader(tc.keys)), tea.WithOutput(io.Discard))
			if !errors.Is(err, tc.err) || !slices.Equal(got, tc.want) || (got == nil) != (tc.want == nil) {
				t.Errorf("got %#v, %v; want %#v, %v", got, err, tc.want, tc.err)
			}
			if !options[0].Checked || !options[1].Checked {
				t.Error("the caller's options were modified")
			}
		})
	}
}

// TestView checks what is on screen before and after answering.
func TestView(t *testing.T) {
	m := newModel("Pick", []Option{{"a", "First", true}, {"b", "Second", false}})
	for _, want := range []string{"Pick", "> [x] First", "  [ ] Second"} {
		if !strings.Contains(m.View().Content, want) {
			t.Errorf("view misses %q:\n%s", want, m.View().Content)
		}
	}
	m.done = true
	if m.View().Content != "" {
		t.Error("the prompt stays on screen after answering")
	}
}
