package ui

import (
	"bytes"
	"fmt"
	"strings"
	"sync"
	"time"

	"charm.land/lipgloss/v2"

	"charm.land/bubbles/v2/spinner"
)

type status int

const (
	statusPending status = iota
	statusRunning
	statusSuccess
	statusFailed
	// statusCanceled tasks are summarized in one line, they only stopped
	// because another task failed.
	statusCanceled
)

// Task is a single unit of work within a Progress.
type Task struct {
	p        *Progress
	mu       sync.Mutex
	name     string // immutable, read without mu
	status   status
	message  string
	size     string
	detail   string
	output   bytes.Buffer
	start    time.Time
	duration time.Duration
}

// ------------------------------------------------------------------------------------------------
// ~ Public methods
// ------------------------------------------------------------------------------------------------

// Play marks the task as running.
func (t *Task) Play() {
	c := t.p.lockedColumns()

	t.mu.Lock()
	t.status = statusRunning
	t.start = time.Now()
	line := t.render(c, -1)
	t.mu.Unlock()

	if t.p.mode == modeLine {
		t.p.emit(line)
	}
}

// Detail sets a note shown while the task is running, e.g. its directory.
func (t *Task) Detail(detail string) {
	t.mu.Lock()
	t.detail = detail
	t.mu.Unlock()
}

// Size sets a size shown in front of the duration once the task finished.
func (t *Task) Size(size string) {
	t.mu.Lock()
	t.size = size
	t.mu.Unlock()
}

// Success marks the task as succeeded.
func (t *Task) Success(message ...string) { t.finish(statusSuccess, message) }

// Fail marks the task as failed; the message is printed after Stop.
func (t *Task) Fail(message ...string) { t.finish(statusFailed, message) }

// Cancel marks the task as canceled.
func (t *Task) Cancel() { t.finish(statusCanceled, nil) }

// ------------------------------------------------------------------------------------------------
// ~ Private methods
// ------------------------------------------------------------------------------------------------

func (t *Task) finish(s status, message []string) {
	c := t.p.lockedColumns()

	t.mu.Lock()
	t.status = s
	t.message = strings.Join(message, " ")

	if !t.start.IsZero() {
		t.duration = time.Since(t.start)
	}

	line := t.render(c, 0)
	t.mu.Unlock()

	if s != statusCanceled {
		t.p.emit(line)
	}
}

func (t *Task) finished() bool {
	return t.status != statusPending && t.status != statusRunning
}

// render returns the task as a row: icon, name, then the running detail or
// the size and duration aligned right. A negative frame renders a running
// task without spinner, for line mode. t.mu must be held.
func (t *Task) render(c columns, frame int) string {
	line := t.icon(frame) + " " + padRight(t.name, c.name)

	var right []string

	switch {
	case t.status == statusRunning && t.detail != "":
		line += "  " + styleMuted.Render(t.detail)
	case t.finished():
		if t.size != "" {
			right = append(right, styleMuted.Render(iconSize+" "+padLeft(t.size, sizeWidth)))
		}

		if t.duration > 0 {
			// fixed precision keeps the decimal points of all rows aligned
			duration := fmt.Sprintf("%.2fs", t.duration.Seconds())
			if c.rows > 1 || c.width > 0 {
				duration = padLeft(duration, durationWidth)
			}

			right = append(right, styleMuted.Render(iconTimer+" "+duration))
		}
	}

	line = strings.TrimRight(line, " ")

	if len(right) > 0 {
		// right aligned to the usable width, which keeps widthMargin columns
		// free for icons the terminal draws wider than measured
		stats := strings.Join(right, "  ")

		gap := 2
		if c.width > 0 {
			gap = max(c.width-lipgloss.Width(line)-lipgloss.Width(stats), gap)
		}

		line += strings.Repeat(" ", gap) + stats
	}

	return line
}

// icon returns the status icon; t.mu must be held.
func (t *Task) icon(frame int) string {
	switch t.status {
	case statusPending:
		return styleMuted.Render(iconPending)
	case statusRunning:
		if frame < 0 {
			return styleInfo.Render(iconRunning)
		}

		return styleInfo.Render(spinner.MiniDot.Frames[frame%len(spinner.MiniDot.Frames)])
	case statusSuccess:
		return styleSuccess.Render(iconSuccess)
	case statusFailed:
		return styleError.Render(iconError)
	default:
		return styleWarning.Render(iconWarning)
	}
}

// details renders the message of a failed task below its name; t.mu must be held.
func (t *Task) details() string {
	// tabs have no measurable width, the terminal expands them
	message := strings.ReplaceAll(strings.TrimSpace(t.message), "\t", "    ")

	return t.icon(0) + " " + t.name + "\n  " + strings.ReplaceAll(message, "\n", "\n  ")
}
