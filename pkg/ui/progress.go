package ui

import (
	"fmt"
	"io"
	"os"
	"sync"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/foomo/posh/pkg/agent"
	"github.com/foomo/posh/pkg/log"
	"golang.org/x/term"
)

type mode int

const (
	// modeSilent renders no rows, used in agent mode.
	modeSilent mode = iota
	// modeLine prints one line per state change.
	modeLine
	// modeTUI renders live rows on the terminal.
	modeTUI
)

const (
	// heightMargin keeps the live area smaller than the terminal.
	heightMargin = 4
	// durationWidth right aligns the duration column.
	durationWidth = 8
	// sizeWidth right aligns the size column, e.g. 1023.9 MiB.
	sizeWidth = 10
)

// Progress tracks parallel tasks. On a terminal it renders one live row per
// task; with debug logging, CI set or without a terminal it prints one line
// per state change; in agent mode it renders no rows. Failure messages are
// printed once Stop is called.
type Progress struct {
	mode    mode
	stderr  io.Writer
	stdout  io.Writer
	mu      sync.Mutex
	tasks   []*Task
	program *tea.Program
	done    chan struct{}
	stop    sync.Once
}

// ------------------------------------------------------------------------------------------------
// ~ Constructor
// ------------------------------------------------------------------------------------------------

// NewProgress returns a Progress rendering to stderr; call Stop when done.
func NewProgress(l log.Logger) *Progress {
	m := modeLine

	switch {
	case agent.IsAgentMode():
		m = modeSilent
	case l.IsLevel(log.LevelDebug), os.Getenv("CI") != "":
	case term.IsTerminal(int(os.Stderr.Fd())):
		m = modeTUI
	}

	p := newProgress(m, os.Stdout, os.Stderr)

	if p.mode == modeTUI {
		p.done = make(chan struct{})
		p.program = tea.NewProgram(model{p: p},
			tea.WithOutput(os.Stderr),
			tea.WithInput(nil),
			tea.WithoutSignalHandler(),
		)

		go func() {
			defer close(p.done)

			if _, err := p.program.Run(); err != nil {
				l.Debug("progress renderer failed: " + err.Error())
			}
		}()
	}

	return p
}

func newProgress(m mode, stdout, stderr io.Writer) *Progress {
	return &Progress{mode: m, stdout: stdout, stderr: stderr}
}

// ------------------------------------------------------------------------------------------------
// ~ Public methods
// ------------------------------------------------------------------------------------------------

// NewTask adds a pending task.
func (p *Progress) NewTask(name string) *Task {
	t := &Task{p: p, name: name, status: statusPending}

	p.mu.Lock()
	p.tasks = append(p.tasks, t)
	p.mu.Unlock()

	return t
}

// Stop ends live rendering, prints the failure messages and the number of
// canceled tasks. It is safe to call
// multiple times.
func (p *Progress) Stop() {
	p.stop.Do(func() {
		if p.program != nil {
			p.program.Quit()
			<-p.done
		}

		var (
			canceled int
			details  []string
		)

		p.mu.Lock()
		for _, t := range p.tasks {
			t.mu.Lock()
			switch {
			case t.status == statusCanceled:
				canceled++
			case t.status == statusFailed && t.message != "":
				details = append(details, t.details())
			}
			t.mu.Unlock()
		}
		p.mu.Unlock()

		for _, line := range details {
			_, _ = lipgloss.Fprintln(p.stderr, line)
		}

		if canceled > 0 {
			_, _ = lipgloss.Fprintln(p.stderr, styleWarning.Render(iconWarning+" "+fmt.Sprintf("%d canceled", canceled)))
		}
	})
}

// ------------------------------------------------------------------------------------------------
// ~ Private methods
// ------------------------------------------------------------------------------------------------

// columns returns the widths that align all tasks; p.mu must be held.
func (p *Progress) columns() columns {
	ret := columns{rows: len(p.tasks), width: terminalWidth()}
	for _, t := range p.tasks {
		ret.name = max(ret.name, lipgloss.Width(t.name))
	}

	return ret
}

func (p *Progress) lockedColumns() columns {
	p.mu.Lock()
	defer p.mu.Unlock()

	return p.columns()
}

// output returns the writer for subprocess output: streamed in line mode,
// captured otherwise.
func (p *Progress) output(t *Task) io.Writer {
	if p.mode == modeLine {
		return p.stdout
	}

	return &t.output
}

func (p *Progress) emit(line string) {
	switch p.mode {
	case modeTUI:
		p.program.Println(fit(line))
	case modeLine:
		_, _ = lipgloss.Fprintln(p.stderr, line)
	case modeSilent:
	}
}

// columns holds the widths of the aligned task columns.
type columns struct {
	name  int
	rows  int
	width int // terminal width, 0 without terminal
}
