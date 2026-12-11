package task_test

import (
	"os"
	"path"
	"testing"

	testingx "github.com/foomo/go/testing"
	tagx "github.com/foomo/go/testing/tag"
	"github.com/foomo/posh-providers/arbitrary/task"
	"github.com/foomo/posh-providers/pkg/testutils"
	"github.com/foomo/posh/pkg/cache"
	"github.com/foomo/posh/pkg/log"
	"github.com/foomo/posh/pkg/readline"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommandDocs(t *testing.T) {
	testingx.Tags(t, tagx.Short)

	// Not parallel: NewCommand reads its config through viper, which is a singleton.
	cmd, err := task.NewCommand(log.NewFmt(), &cache.MemoryCache{})
	require.NoError(t, err)

	testutils.AssertDescribed(t, "task", cmd)
	testutils.AssertSkilled(t, "task", cmd)
}

func TestCommandNested(t *testing.T) {
	testingx.Tags(t, tagx.Short)

	// Not parallel: NewCommand reads its config through viper, which is a singleton.
	dir := t.TempDir()
	viper.Set("task", map[string]any{"tasks": map[string]any{
		"db": map[string]any{"cmds": []string{"echo db >> " + path.Join(dir, "log")}, "tasks": map[string]any{
			"seed":  map[string]any{"description": "seed", "cmds": []string{"echo seed >> " + path.Join(dir, "log")}},
			"reset": map[string]any{"hidden": true},
		}},
		"init": map[string]any{},
	}})
	t.Cleanup(viper.Reset)

	l := log.NewFmt()
	cmd, err := task.NewCommand(l, &cache.MemoryCache{})
	require.NoError(t, err)

	complete := func(input string) []string {
		r, err := readline.New(l)
		require.NoError(t, err)
		require.NoError(t, r.Parse(input))

		var ret []string
		for _, s := range cmd.Complete(t.Context(), r) {
			ret = append(ret, s.Text)
		}

		return ret
	}

	assert.Equal(t, []string{"db", "init"}, complete("task "))
	assert.Equal(t, []string{"seed"}, complete("task db "))
	assert.Equal(t, []string{"seed"}, complete("task db se"))
	assert.Empty(t, complete("task db seed "))

	r, err := readline.New(l)
	require.NoError(t, err)
	require.NoError(t, r.Parse("task db seed"))
	require.NoError(t, cmd.Execute(t.Context(), r))

	out, err := os.ReadFile(path.Join(dir, "log"))
	require.NoError(t, err)
	assert.Equal(t, "db\nseed\n", string(out), "the parent runs before the nested task")
}
