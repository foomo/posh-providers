# vimongo

> [vi-mongo](https://github.com/kopecmaciej/vi-mongo) — a MongoDB terminal UI client.

Holds a map of name → MongoDB server profile. The names autocomplete in the shell (with their
description). The selected profile resolves to a connection saved in vi-mongo's own config file,
which is passed to the `vi-mongo` CLI as `--connection-name`. `connection` sets that name and
defaults to the profile name. An unknown profile fails with `given profile not found: <name>`.

vi-mongo takes no server URL on its command line. A profile's `url` is instead exported as
`VI_MONGO_URL`, and it only takes effect when the vi-mongo connection is saved with
`url: $VI_MONGO_URL` (vi-mongo expands a URL that is a single env-var reference). Otherwise the
connection's own saved address is used.

A profile can set `urlForward` to reach a server only reachable from inside a cluster: a
`kubectl port-forward` to the given resource is opened, and `url` is treated as a template whose
`{addr}` is replaced by the local address (`127.0.0.1:<port>`). Without `url` it defaults to
`mongodb://{addr}/?directConnection=true`. `urlForward.cluster` selects the kubectl cluster
(defaults to the profile name), and the command must be created with
`vimongo.CommandWithKubectl(...)`; without it, running a `urlForward` profile fails with an error.

An optional `configDir` sets `$XDG_CONFIG_HOME` for the `vi-mongo` process, so its config file
(`<configDir>/vi-mongo/config.yaml`) can be kept alongside the project instead of the user's home
directory. vi-mongo rewrites that file when connections are changed in the UI.

`vi-mongo` is a full-screen interactive TUI: it blocks until quit and cannot be run unattended.

## Usage

```go
package main

import (
  "github.com/foomo/posh-providers/kopecmaciej/vimongo"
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

  cmd, err := vimongo.NewCommand(l, vimongo.CommandWithKubectl(inst.kubectl))
  if err != nil {
    return nil, errors.Wrap(err, "failed to create vimongo command")
  }

  inst.commands.Add(cmd)

  return inst, nil
}
```

Options:

- `vimongo.WithName(name)` — register the command under another name (default `vimongo`).
- `vimongo.WithConfigKey(key)` — read the config from another key (default `vimongo`).
- `vimongo.CommandWithKubectl(kubectl)` — enable `urlForward` profiles.

## Commands

```shell
> vimongo <profile> [args...]
```

Everything after the profile name is forwarded to the `vi-mongo` CLI, e.g. `--jump db/collection`.

```shell
> vimongo local
> vimongo cluster --jump app/users
```

## Configuration

```yaml
## vimongo
vimongo:
  # $XDG_CONFIG_HOME for the vi-mongo process (optional)
  configDir: .posh/config
  profiles:
    local:
      # vi-mongo connection name, defaults to the profile name (optional)
      connection: local
      description: Local dev server
    cluster:
      # Template for VI_MONGO_URL; {addr} is the local port-forward address (optional)
      url: mongodb://{addr}/?directConnection=true
      urlForward:
        resource: svc/mongodb
        namespace: mongodb
        port: 27017
        # kubectl cluster, defaults to the profile name (optional)
        cluster: ""
        # kubectl profile (optional)
        profile: ""
      description: In-cluster server via port-forward
```

The matching vi-mongo config (`.posh/config/vi-mongo/config.yaml`):

```yaml
connections:
  - name: local
    url: mongodb://localhost:27017
  - name: cluster
    url: $VI_MONGO_URL
```
