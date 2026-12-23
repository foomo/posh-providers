# gnat

> [gnat](https://github.com/galaxy-io/gnat) — a NATS JetStream terminal UI client.

Holds a color theme and a map of name → NATS server profile. The names autocomplete in the shell
(with their description); the selected name resolves to its profile and its URL is passed to the
`gnat` CLI as `-url`, along with `-theme` when a theme is configured. An unknown name fails with
`given profile not found: <name>`.

A profile can set `urlForward` instead of `url` to reach a server only reachable from inside a
cluster: a `kubectl port-forward` to the given resource is opened and its local address
(`127.0.0.1:<port>`) is passed as `-url`. `urlForward.cluster` selects the kubectl cluster (defaults
to the profile name), and the command must be created with `gnat.CommandWithKubectl(...)`; without
it, running a `urlForward` profile fails with an error.

An optional `configDir` sets `$XDG_CONFIG_HOME` for the `gnat` process, so its configuration files
can be kept alongside the project instead of the user's home directory.

`gnat` is a full-screen interactive TUI: it blocks until quit and cannot be run unattended.

## Usage

```go
package main

import (
  "github.com/foomo/posh-providers/galaxy/gnat"
  "github.com/foomo/posh-providers/kubernetes/kubectl"
  "github.com/foomo/posh/pkg/cache"
  "github.com/foomo/posh/pkg/command"
  "github.com/foomo/posh/pkg/log"
  "github.com/foomo/posh/pkg/plugin"
  "github.com/pkg/errors"
)

type Plugin struct {
  l        log.Logger
  cache    cache.Cache
  kubectl  *kubectl.Kubectl
  commands command.Commands
}

func New(l log.Logger) (plugin.Plugin, error) {
  var err error

  inst := &Plugin{
    l:        l,
    cache:    cache.NewMemoryCache(),
    commands: command.Commands{},
  }

  // kubectl is only needed for urlForward profiles; create it before the command
  inst.kubectl, err = kubectl.New(l, inst.cache)
  if err != nil {
    return nil, errors.Wrap(err, "failed to create kubectl")
  }

  cmd, err := gnat.NewCommand(l, gnat.CommandWithKubectl(inst.kubectl))
  if err != nil {
    return nil, errors.Wrap(err, "failed to create gnat command")
  }

  inst.commands.Add(cmd)

  return inst, nil
}
```

Options:

- `gnat.WithName(name)` — register the command under another name (default `gnat`).
- `gnat.WithConfigKey(key)` — read the config from another key (default `gnat`).
- `gnat.CommandWithKubectl(kubectl)` — enable `urlForward` profiles.

## Commands

```shell
> gnat <profile> [args...]
```

Everything after the profile name is forwarded to the `gnat` CLI. `-url` and `-theme` are already
set from the config, so don't pass them again.

```shell
> gnat local
> gnat cluster
```

## Configuration

```yaml
## gnat
gnat:
  # Color theme, passed as -theme (optional)
  theme: tokyonight-night
  # $XDG_CONFIG_HOME for the gnat process (optional)
  configDir: .posh/config/gnat
  profiles:
    local:
      url: nats://localhost:4222
      description: Local dev server
    prod:
      url: nats://nats.prod.example.com:4222
      description: Production
    cluster:
      urlForward:
        resource: svc/nats
        namespace: gnat
        port: 4222
        # kubectl cluster, defaults to the profile name (optional)
        cluster: ""
        # kubectl profile (optional)
        profile: ""
      description: In-cluster server via port-forward
```
