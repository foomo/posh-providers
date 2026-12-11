package ui

import (
	"os"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"
)

// widthMargin is the number of terminal columns kept free, see terminalWidth.
const widthMargin = 4

const (
	iconRunning = "⎈"
	iconSuccess = "✓"
	iconWarning = "⚠"
	iconError   = "⛌"
	iconPending = "⏸"
	iconTimer   = "⏱"
	iconSize    = "◳"
)

var (
	styleInfo    = lipgloss.NewStyle().Foreground(lipgloss.Cyan)
	styleSuccess = lipgloss.NewStyle().Foreground(lipgloss.Green)
	styleWarning = lipgloss.NewStyle().Foreground(lipgloss.Yellow)
	styleError   = lipgloss.NewStyle().Foreground(lipgloss.Red)
	styleMuted   = lipgloss.NewStyle().Faint(true)
)

// terminalWidth returns the usable width of the stderr terminal, 0 without
// one. The last columns stay free: a line filling them, or icons the terminal
// draws wider than measured, would wrap and garble the live area.
func terminalWidth() int {
	if width, _, err := term.GetSize(int(os.Stderr.Fd())); err == nil && width > widthMargin {
		return width - widthMargin
	}

	return 0
}

// fit hard wraps lines printed above the live area to the terminal; a line
// the terminal wraps itself would leave a copy of the live area behind.
func fit(line string) string {
	if width := terminalWidth(); width > 0 {
		return ansi.Hardwrap(line, width, true)
	}

	return line
}

func padRight(s string, width int) string {
	return s + strings.Repeat(" ", max(width-lipgloss.Width(s), 0))
}

func padLeft(s string, width int) string {
	return strings.Repeat(" ", max(width-lipgloss.Width(s), 0)) + s
}
