package tempo_test

import (
	"testing"

	testingx "github.com/foomo/go/testing"
	tagx "github.com/foomo/go/testing/tag"
	"github.com/foomo/posh-providers/galaxy/tempo"
	"github.com/foomo/posh/pkg/log"
	"github.com/foomo/posh/pkg/readline"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestExecuteMissingURL covers profiles that resolve to no URL. posh's shell
// joins argv into one `sh -c` string, so an empty --address value vanished and
// tempo read the next flag (`--theme`) as the server address. That happened
// when a profile used urlForward without a kubectl wired in.
//
// Not parallel: NewCommand reads config through viper, which is a singleton.
func TestExecuteMissingURL(t *testing.T) {
	testingx.Tags(t, tagx.Short)

	viper.Set("tempo", map[string]any{
		"theme": "tokyonight-night",
		"profiles": map[string]any{
			"forward": map[string]any{"urlForward": map[string]any{"resource": "svc/temporal", "port": 7233}},
			"empty":   map[string]any{"description": "no url"},
		},
	})
	t.Cleanup(viper.Reset)

	cmd, err := tempo.NewCommand(log.NewFmt())
	require.NoError(t, err)

	for name, want := range map[string]string{
		"forward": "no kubectl is configured",
		"empty":   "neither url nor urlForward",
	} {
		r, err := readline.New(log.NewFmt())
		require.NoError(t, err)
		require.NoError(t, r.Parse("tempo "+name))
		assert.ErrorContains(t, cmd.Execute(t.Context(), r), want, name)
	}
}
