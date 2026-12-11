package ui

import (
	"context"
	"io"
	"strings"

	"github.com/foomo/posh/pkg/log"
	"golang.org/x/sync/errgroup"
)

// Job is a unit of work run by Run. Run receives the job's task and the
// writer its subprocess output goes to: streamed in line mode, captured and
// shown on failure otherwise. Jobs must not prompt: captured output hides the
// prompt, so give subprocesses no stdin.
type Job struct {
	Name string
	Run  func(ctx context.Context, t *Task, out io.Writer) error
}

// Run executes jobs with at most limit in parallel (limit < 1 means 1) and
// renders them as a Progress. It returns the first error; jobs not started
// by then are marked canceled.
func Run(ctx context.Context, l log.Logger, limit int, jobs ...Job) error {
	p := NewProgress(l)
	defer p.Stop()

	return run(ctx, p, limit, jobs...)
}

func run(ctx context.Context, p *Progress, limit int, jobs ...Job) error {
	tasks := make([]*Task, len(jobs))
	for i, j := range jobs {
		tasks[i] = p.NewTask(j.Name)
	}

	wg, ctx := errgroup.WithContext(ctx)
	wg.SetLimit(max(limit, 1))

	for i, j := range jobs {
		t := tasks[i]

		wg.Go(func() error {
			if err := ctx.Err(); err != nil {
				t.Cancel()
				return err
			}

			t.Play()

			if err := j.Run(ctx, t, p.output(t)); err != nil {
				t.Fail(failure(t, err))
				return err
			}

			t.Success()

			return nil
		})
	}

	return wg.Wait()
}

// failure returns the captured output followed by err.
func failure(t *Task, err error) string {
	t.mu.Lock()
	defer t.mu.Unlock()

	if output := strings.TrimSpace(t.output.String()); output != "" {
		return output + "\n" + err.Error()
	}

	return err.Error()
}
