package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type tickMsg struct{}

// model renders the pending and running tasks; finished tasks are printed
// above the live area through Program.Println.
type model struct {
	p      *Progress
	frame  int
	height int
}

func (m model) Init() tea.Cmd {
	return tick()
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tickMsg:
		m.frame++
		return m, tick()
	case tea.WindowSizeMsg:
		m.height = msg.Height
	}

	return m, nil
}

func (m model) View() tea.View {
	m.p.mu.Lock()
	defer m.p.mu.Unlock()

	// running tasks first, so they stay visible when the area is capped
	var running, pending []string

	c := m.p.columns()

	for _, t := range m.p.tasks {
		t.mu.Lock()
		switch t.status {
		case statusRunning:
			running = append(running, t.render(c, m.frame))
		case statusPending:
			pending = append(pending, t.render(c, m.frame))
		default:
		}
		t.mu.Unlock()
	}

	lines := slices.Concat(running, pending)

	// cap the live area to the terminal, it can not update lines scrolled out of view
	if limit := m.height - heightMargin; m.height > 0 && len(lines) > limit {
		limit = max(limit-1, 0)
		lines = append(lines[:limit], styleMuted.Render(fmt.Sprintf("  … %d more", len(lines)-limit)))
	}

	// wrapped lines would garble the live area
	if width := terminalWidth(); width > 0 {
		for i, line := range lines {
			lines[i] = ansi.Truncate(line, width, "…")
		}
	}

	return tea.NewView(strings.Join(lines, "\n"))
}

func tick() tea.Cmd {
	return tea.Tick(spinner.MiniDot.FPS, func(time.Time) tea.Msg { return tickMsg{} })
}
