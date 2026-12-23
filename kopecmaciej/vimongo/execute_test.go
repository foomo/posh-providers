package vimongo_test

import (
	"os"
	"path"
	"testing"

	testingx "github.com/foomo/go/testing"
	tagx "github.com/foomo/go/testing/tag"
	"github.com/foomo/posh-providers/kopecmaciej/vimongo"
	"github.com/foomo/posh/pkg/log"
	"github.com/foomo/posh/pkg/readline"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestExecute covers what reaches the vi-mongo process: the connection name as
// argv, the URL and configDir as environment. A stub `vi-mongo` earlier on PATH
// records the real invocation.
//
// Not parallel: NewCommand reads config through viper, which is a singleton,
// and this mutates PATH.
func TestExecute(t *testing.T) {
	testingx.Tags(t, tagx.Short)

	bin := t.TempDir()
	record := path.Join(bin, "invocation.txt")
	stub := "#!/bin/sh\n{ echo \"ARGV=$*\"; echo \"ARGC=$#\"; echo \"URL=$" + vimongo.URLEnv + "\"; echo \"XDG=$XDG_CONFIG_HOME\"; } > " + record + "\n"
	require.NoError(t, os.WriteFile(path.Join(bin, "vi-mongo"), []byte(stub), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(vimongo.URLEnv, "")
	t.Setenv("XDG_CONFIG_HOME", "")

	viper.Set("vimongo", map[string]any{
		"configDir": "devops/config",
		"profiles": map[string]any{
			"local":   map[string]any{"url": "mongodb://localhost:27017/?a=1&b=2"},
			"saved":   map[string]any{"connection": "Bob's Saved"},
			"forward": map[string]any{"urlForward": map[string]any{"resource": "svc/mongo", "port": 27017}},
		},
	})
	t.Cleanup(viper.Reset)

	cmd, err := vimongo.NewCommand(log.NewFmt())
	require.NoError(t, err)

	run := func(line string) error {
		r, err := readline.New(log.NewFmt())
		require.NoError(t, err)
		require.NoError(t, r.Parse(line))

		return cmd.Execute(t.Context(), r)
	}

	cwd, err := os.Getwd()
	require.NoError(t, err)

	require.NoError(t, run("vimongo local"))

	out, err := os.ReadFile(record)
	require.NoError(t, err)
	assert.Equal(t,
		"ARGV=--connection-name local\nARGC=2\nURL=mongodb://localhost:27017/?a=1&b=2\nXDG="+path.Join(cwd, "devops/config")+"\n",
		string(out), "connection defaults to the profile name; url and absolute configDir go to the environment")

	require.NoError(t, run("vimongo saved"))

	out, err = os.ReadFile(record)
	require.NoError(t, err)
	assert.Contains(t, string(out), "ARGV=--connection-name Bob's Saved\nARGC=2\n",
		"a connection name with spaces or quotes must stay one argument")
	assert.Contains(t, string(out), "URL=\n", "no url means VI_MONGO_URL stays unset")

	require.ErrorContains(t, run("vimongo forward"), "no kubectl is configured")
	require.ErrorContains(t, run("vimongo unknown"), "given profile not found: unknown")
}
