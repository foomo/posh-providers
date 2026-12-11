package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRun(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		mode     mode
		jobs     []Job
		wantErr  bool
		stdout   []string
		stderr   []string
		noStderr []string
	}{
		{
			name:   "line mode streams output",
			mode:   modeLine,
			jobs:   []Job{job("a", "out a", nil), job("b", "out b", nil)},
			stdout: []string{"out a", "out b"},
			stderr: []string{"a", "b"},
		},
		{
			name:     "silent mode captures output, shows it on failure",
			mode:     modeSilent,
			jobs:     []Job{job("a", "out a", nil), job("b", "out b", errors.New("boom"))},
			wantErr:  true,
			stderr:   []string{"out b", "boom"},
			noStderr: []string{"out a"},
		},
		{
			name:    "jobs after a failure are canceled",
			mode:    modeSilent,
			jobs:    []Job{job("a", "", errors.New("boom")), job("b", "", nil), job("c", "", nil)},
			wantErr: true,
			stderr:  []string{"2 canceled"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			p := newProgress(tt.mode, &stdout, &stderr)
			err := run(t.Context(), p, 1, tt.jobs...)
			p.Stop()

			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}

			for _, s := range tt.stdout {
				assert.Contains(t, stdout.String(), s)
			}

			for _, s := range tt.stderr {
				assert.Contains(t, stderr.String(), s)
			}

			for _, s := range tt.noStderr {
				assert.NotContains(t, stderr.String(), s)
			}
		})
	}
}

func TestRunLimit(t *testing.T) {
	t.Parallel()

	var running, peak atomic.Int32

	jobs := make([]Job, 8)
	for i := range jobs {
		jobs[i] = Job{Name: fmt.Sprint(i), Run: func(ctx context.Context, t *Task, out io.Writer) error {
			n := running.Add(1)
			defer running.Add(-1)

			for {
				if old := peak.Load(); n <= old || peak.CompareAndSwap(old, n) {
					break
				}
			}

			return nil
		}}
	}

	require.NoError(t, run(t.Context(), newProgress(modeSilent, io.Discard, io.Discard), 2, jobs...))
	assert.LessOrEqual(t, peak.Load(), int32(2))
}

func job(name, output string, err error) Job {
	return Job{Name: name, Run: func(ctx context.Context, t *Task, out io.Writer) error {
		if output != "" {
			_, _ = io.WriteString(out, strings.TrimSpace(output)+"\n")
		}

		return err
	}}
}
