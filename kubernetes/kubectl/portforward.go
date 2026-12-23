package kubectl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	gonet "github.com/foomo/go/net"
)

// PortForwardTo opens a `kubectl port-forward` to target on target.Cluster, or on fallbackCluster if that is
// unset, and returns the new context, the local address and a function that stops the session. It returns an
// error if k is nil, so a command created without kubectl reports a urlForward profile instead of skipping it,
// or if the port-forward cannot be established.
func (k *Kubectl) PortForwardTo(ctx context.Context, target PortForwardTarget, fallbackCluster string) (context.Context, string, context.CancelFunc, error) {
	if k == nil {
		return ctx, "", nil, errors.New("urlForward is set but no kubectl is configured (see CommandWithKubectl)")
	}

	cluster := target.Cluster
	if cluster == "" {
		cluster = fallbackCluster
	}

	ctx, addr, cancel := k.Cluster(cluster).PortForward(ctx, target)
	if err := context.Cause(ctx); err != nil {
		cancel()

		return ctx, "", nil, err
	}

	return ctx, addr, cancel, nil
}

// PortForward sets up a `kubectl port-forward` session to forward a local port to a target in a Kubernetes cluster.
// It returns a new context, the local address for the port forward, and a function to cancel the port-forward session.
// If the port-forward cannot be established, the returned context is already cancelled and context.Cause reports why,
// including kubectl's error output.
func PortForward(ctx context.Context, cluster *Cluster, target PortForwardTarget) (context.Context, string, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	stop := func() { cancel(nil) }

	freePort, err := gonet.FreePort(ctx)
	if err != nil {
		cancel(fmt.Errorf("kubectl port-forward: %w", err))
		return ctx, "", stop
	}

	portMapping := fmt.Sprintf("%d:%d", freePort, target.Port)

	var stderr bytes.Buffer

	pf := exec.CommandContext(ctx, "kubectl",
		"--namespace", target.Namespace,
		"port-forward", target.Resource, portMapping,
	)
	pf.Stderr = &stderr

	pf.Env = append(os.Environ(), cluster.Env(target.Profile))

	cluster.l.Debugf("Starting kubectl port-forward %s.%s [%s]", target.Namespace, target.Resource, portMapping)

	if err := pf.Start(); err != nil {
		cancel(fmt.Errorf("kubectl port-forward: %w", err))
		return ctx, "", stop
	}

	// Reap kubectl when it exits, and stop waiting for the port as soon as it does.
	exited := make(chan struct{})

	go func() {
		_ = pf.Wait()

		close(exited)
	}()

	waitCtx, waitCancel := context.WithCancel(ctx)
	defer waitCancel()

	go func() {
		select {
		case <-exited:
			waitCancel()
		case <-waitCtx.Done():
		}
	}()

	addr := fmt.Sprintf("127.0.0.1:%d", freePort)
	if err := gonet.WaitFor(waitCtx, "tcp", addr, 10*time.Second); err != nil {
		// Stop kubectl and wait for it, so its stderr is fully copied before reading it.
		_ = pf.Process.Kill()

		<-exited

		cancel(fmt.Errorf("kubectl port-forward %s/%s on cluster %s: %w: %s",
			target.Namespace, target.Resource, cluster.Name(), err, strings.TrimSpace(stderr.String())))

		return ctx, "", stop
	}

	return ctx, addr, stop
}
