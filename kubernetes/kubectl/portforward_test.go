package kubectl_test

import (
	"context"
	"os"
	"path"
	"testing"
	"time"

	testingx "github.com/foomo/go/testing"
	tagx "github.com/foomo/go/testing/tag"
	"github.com/foomo/posh-providers/kubernetes/kubectl"
	"github.com/foomo/posh/pkg/cache"
	"github.com/foomo/posh/pkg/log"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPortForwardFailure covers a port-forward that kubectl rejects. The
// returned context used to be cancelled with no visible reason, so callers
// only reported "context canceled", and only after the full 10s wait.
//
// Not parallel: this mutates PATH and the viper singleton.
func TestPortForwardFailure(t *testing.T) {
	testingx.Tags(t, tagx.Short)

	bin := t.TempDir()
	stub := "#!/bin/sh\necho 'Error from server (NotFound): services \"mongo\" not found' >&2\nexit 1\n"
	require.NoError(t, os.WriteFile(path.Join(bin, "kubectl"), []byte(stub), 0o700))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// New sets KUBECONFIG; t.Setenv restores it afterwards.
	t.Setenv("KUBECONFIG", "")
	viper.Set("kubectl", map[string]any{"configPath": t.TempDir()})
	t.Cleanup(viper.Reset)

	k, err := kubectl.New(log.NewFmt(), cache.NewMemoryCache())
	require.NoError(t, err)

	start := time.Now()

	ctx, addr, cancel := k.Cluster("local").PortForward(t.Context(), kubectl.PortForwardTarget{
		Resource: "svc/mongo", Namespace: "db", Port: 27017,
	})
	defer cancel()

	assert.Empty(t, addr)
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.ErrorContains(t, context.Cause(ctx), `services "mongo" not found`)
	assert.Less(t, time.Since(start), 5*time.Second, "an exited kubectl must not wait for the full timeout")
}
