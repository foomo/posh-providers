package kubeforward

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	gokaziconfig "github.com/foomo/gokazi/pkg/config"
	"github.com/foomo/gokazi/pkg/gokazi"
	"github.com/foomo/posh-providers/kubernetes/kubectl"
	"github.com/foomo/posh/pkg/command"
	"github.com/foomo/posh/pkg/command/tree"
	"github.com/foomo/posh/pkg/env"
	"github.com/foomo/posh/pkg/log"
	"github.com/foomo/posh/pkg/prompt/goprompt"
	"github.com/foomo/posh/pkg/readline"
	"github.com/foomo/posh/pkg/util/suggests"
	"github.com/pkg/errors"
	"github.com/spf13/viper"
)

//go:embed SKILL.md
var skill string

// skillName is the placeholder the embedded SKILL.md uses wherever the command's
// own name appears. Skill substitutes the name the command is registered under,
// which is not necessarily the default: a fragment hardcoding the default tells
// an agent to run a command the project may not have.
const skillName = "{{cmd}}"

type (
	// Command manages named `kubectl port-forward` processes as background
	// gokazi tasks, exposed as a posh command.
	Command struct {
		l           log.Logger
		gk          *gokazi.Gokazi
		cfg         Config
		name        string
		configKey   string
		kubectl     *kubectl.Kubectl
		commandTree tree.Root
	}
	// CommandOption configures a Command during construction.
	CommandOption func(*Command)
)

// ------------------------------------------------------------------------------------------------
// ~ Options
// ------------------------------------------------------------------------------------------------

// CommandWithName sets the name the command is registered under, overriding
// the default "kubeforward".
func CommandWithName(v string) CommandOption {
	return func(o *Command) {
		o.name = v
	}
}

// CommandWithConfigKey sets the viper key the command reads its Config from,
// overriding the default "kubeforward".
func CommandWithConfigKey(v string) CommandOption {
	return func(o *Command) {
		o.configKey = v
	}
}

// ------------------------------------------------------------------------------------------------
// ~ Constructor
// ------------------------------------------------------------------------------------------------

// NewCommand builds the kubeforward Command, reading its Config from the
// configKey (default "kubeforward") after applying opts and registering a
// gokazi task for each configured port forward. It returns an error if the
// config unmarshal fails.
func NewCommand(l log.Logger, gk *gokazi.Gokazi, kubectl *kubectl.Kubectl, opts ...CommandOption) (*Command, error) {
	inst := &Command{
		l:         l.Named("kubeforward"),
		gk:        gk,
		name:      "kubeforward",
		configKey: "kubeforward",
		kubectl:   kubectl,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(inst)
		}
	}

	if err := viper.UnmarshalKey(inst.configKey, &inst.cfg); err != nil {
		return nil, err
	}

	for key, portForward := range inst.cfg {
		inst.gk.Add("kubeforward."+key, inst.task(portForward, ""))
	}

	inst.commandTree = tree.New(&tree.Node{
		Name:        inst.name,
		Description: "Manage kubectl port forwards",
		Nodes: []*tree.Node{
			{
				Name:        "connect",
				Description: "Start a port forwaring process",
				Values:      nil,
				Args: tree.Args{
					{
						Name:        "name",
						Description: "Port forward name",
						Repeat:      true,
						Optional:    false,
						Suggest: func(ctx context.Context, t tree.Root, r *readline.Readline) []goprompt.Suggest {
							return suggests.List(inst.cfg.Names())
						},
					},
				},
				Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
					fs.Internal().String("profile", "", "Profile to use")
					fs.Internal().Bool("debug", false, "Debug mode")

					return nil
				},
				Execute: inst.connect,
			},
			{
				Name:        "disconnect",
				Description: "Stop a port forwaring process",
				Values:      nil,
				Args: tree.Args{
					{
						Name:        "name",
						Description: "Port forward name",
						Repeat:      true,
						Optional:    true,
						Suggest: func(ctx context.Context, t tree.Root, r *readline.Readline) []goprompt.Suggest {
							return suggests.List(inst.cfg.Names())
						},
					},
				},
				Execute: inst.disconnect,
			},
		},
	})

	return inst, nil
}

// ------------------------------------------------------------------------------------------------
// ~ Public methods
// ------------------------------------------------------------------------------------------------

// Name returns the name the command is registered under.
func (c *Command) Name() string {
	return c.commandTree.Node().Name
}

// Description returns the command tree's root description.
func (c *Command) Description() string {
	return c.commandTree.Node().Description
}

// Complete returns completion suggestions for the current readline input.
func (c *Command) Complete(ctx context.Context, r *readline.Readline) []goprompt.Suggest {
	return c.commandTree.Complete(ctx, r)
}

// Execute runs the matched node (connect or disconnect) of the command tree
// for the given readline input.
func (c *Command) Execute(ctx context.Context, r *readline.Readline) error {
	return c.commandTree.Execute(ctx, r)
}

// Help returns the rendered help text for the current readline input.
func (c *Command) Help(ctx context.Context, r *readline.Readline) string {
	return c.commandTree.Help(ctx, r)
}

// Describe implements the optional command.Describer interface, letting
// `posh agent catalog` describe this command's subtree.
func (c *Command) Describe(ctx context.Context) command.CommandInfo {
	return c.commandTree.Describe(ctx)
}

// Skill implements the optional command.Skiller interface. The catalog renders
// `connect` and `disconnect` as symmetric verbs over an optional name; what it
// cannot show is that omitting the name on `disconnect` stops every configured
// forward, that both leave background processes in the shared gokazi registry, and
// that --debug runs in the foreground and blocks.
func (c *Command) Skill(ctx context.Context, name string) string {
	return strings.ReplaceAll(skill, skillName, name)
}

// SkillMetadata implements the optional command.SkillMetadataer interface,
// supplying the frontmatter of this command's generated skill. The description
// names the symptom - a local port to reach an in-cluster service - rather than
// the tool, because that is how a request for a port forward is phrased.
func (c *Command) SkillMetadata(ctx context.Context, name string) command.SkillMetadata {
	return command.SkillMetadata{
		Description: "Use when reaching a service inside a Kubernetes cluster from localhost - " +
			"opening a tunnel to a cluster database, cache or admin UI, connecting a local " +
			"tool or client to a remote port, listing which forwards this project defines, or " +
			"stopping one that is holding a port. Also for \"port already in use\" and " +
			"leftover kubectl port-forward processes.",
	}
}

// ------------------------------------------------------------------------------------------------
// ~ Private methods
// ------------------------------------------------------------------------------------------------

func (c *Command) disconnect(ctx context.Context, r *readline.Readline) error {
	names := c.cfg.Names()
	if r.Args().LenGt(1) {
		names = r.Args().From(1)
	}

	for _, name := range names {
		pf, ok := c.cfg[name]
		if !ok {
			return errors.Errorf("port forward %s not found", name)
		}

		c.l.Infof("Stopping port forward %s.%s [%s]", pf.Cluster, pf.Target, pf.Port)

		if err := c.gk.Stop(ctx, "kubeforward."+name); errors.Is(err, gokazi.ErrNotRunning) || errors.Is(err, gokazi.ErrNotFound) {
			c.l.Warn("Task: kubeforward." + name + " not running")
		} else if err != nil {
			return errors.Wrap(err, "failed to stop port forward: "+name)
		}
	}

	return nil
}

func (c *Command) connect(ctx context.Context, r *readline.Readline) error {
	fs := r.FlagSets().Default()
	ifs := r.FlagSets().Internal()

	debug, err := ifs.GetBool("debug")
	if err != nil {
		return err
	}

	profile, err := ifs.GetString("profile")
	if err != nil {
		return err
	}

	for _, value := range r.Args().From(1) {
		pf, ok := c.cfg[value]
		if !ok {
			return errors.Errorf("port forward %s not found", value)
		}

		c.l.Infof("Starting port forward %s.%s [%s]", pf.Cluster, pf.Target, pf.Port)

		// Re-register with the profile's kubeconfig so gokazi matches this process.
		task := c.task(pf, profile)
		c.gk.Add("kubeforward."+value, task)

		cmd := exec.CommandContext(ctx, task.Name, task.Args...)
		cmd.Args = append(cmd.Args, fs.Visited().Args()...)
		cmd.Args = append(cmd.Args, r.AdditionalArgs()...)

		if debug {
			cmd.Stderr = os.Stderr

			cmd.Stdout = os.Stdout
			if err := cmd.Run(); err != nil {
				return err
			}

			return nil
		}

		if err := c.gk.Start(context.WithoutCancel(ctx), "kubeforward."+value, cmd); errors.Is(err, gokazi.ErrAlreadyRunning) {
			c.l.Warn("Task: kubeforward." + value + " already running")
		} else if err != nil {
			return err
		}

		time.Sleep(time.Second)

		if t, err := c.gk.Find(ctx, "kubeforward."+value); err != nil {
			return err
		} else if !t.Running {
			return errors.Errorf("port forward %s not running", value)
		}
	}

	return nil
}

// task returns the gokazi task for pf. The kubeconfig is passed as an argument,
// not via KUBECONFIG, because gokazi matches processes by their arguments: forwards
// with the same target and port on different clusters would otherwise collide.
func (c *Command) task(pf PortForward, profile string) gokaziconfig.Task {
	description := fmt.Sprintf("Kubectl port-forward: %s.%s [%s]", pf.Cluster, pf.Target, pf.Port)
	if pf.Description != "" {
		description = pf.Description
	}

	return gokaziconfig.Task{
		Name:        "kubectl",
		Description: description,
		Cwd:         env.ProjectRoot(),
		Args: []string{
			"port-forward", pf.Target, pf.Port,
			"--namespace", pf.Namespace,
			"--kubeconfig", c.kubectl.Cluster(pf.Cluster).Config(profile),
		},
	}
}
