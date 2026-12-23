package vimongo

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/foomo/posh-providers/kubernetes/kubectl"
	"github.com/foomo/posh/pkg/command"
	"github.com/foomo/posh/pkg/command/tree"
	"github.com/foomo/posh/pkg/log"
	"github.com/foomo/posh/pkg/prompt/suggest"
	"github.com/foomo/posh/pkg/readline"
	"github.com/foomo/posh/pkg/shell"
	"github.com/foomo/posh/pkg/util"
	"github.com/spf13/viper"
)

//go:embed SKILL.md
var skill string

// skillName is the placeholder the embedded SKILL.md uses wherever the command's
// own name appears. Skill substitutes the name the command is registered under.
const skillName = "{{cmd}}"

const (
	// URLEnv is the environment variable the resolved profile URL is exported
	// as. A vi-mongo connection picks it up with `url: $VI_MONGO_URL`.
	URLEnv = "VI_MONGO_URL"
	// defaultForwardURL is the URL template used for urlForward profiles that
	// set no url.
	defaultForwardURL = "mongodb://{addr}/?directConnection=true"
)

type (
	// Command is the posh command that drives the vi-mongo terminal UI against
	// a configured MongoDB server profile.
	Command struct {
		l           log.Logger
		cfg         Config
		name        string
		configKey   string
		kubectl     *kubectl.Kubectl
		commandTree tree.Root
	}
	// CommandOption configures a Command in NewCommand.
	CommandOption func(*Command)
)

// ------------------------------------------------------------------------------------------------
// ~ Options
// ------------------------------------------------------------------------------------------------

// WithName sets the name the command is registered under, overriding the
// default "vimongo".
func WithName(v string) CommandOption {
	return func(o *Command) {
		o.name = v
	}
}

// WithConfigKey sets the viper key the command reads its Config from,
// overriding the default "vimongo".
func WithConfigKey(v string) CommandOption {
	return func(o *Command) {
		o.configKey = v
	}
}

// CommandWithKubectl sets the kubectl client used to open a port-forward for
// profiles that configure urlForward. Required only for those profiles.
func CommandWithKubectl(kubectl *kubectl.Kubectl) CommandOption {
	return func(o *Command) {
		o.kubectl = kubectl
	}
}

// ------------------------------------------------------------------------------------------------
// ~ Constructor
// ------------------------------------------------------------------------------------------------

// NewCommand creates a Command, unmarshalling its Config from viper under
// configKey ("vimongo" unless overridden by WithConfigKey). It returns an
// error if the config cannot be unmarshalled.
func NewCommand(l log.Logger, opts ...CommandOption) (*Command, error) {
	inst := &Command{
		l:         l.Named("vimongo"),
		name:      "vimongo",
		configKey: "vimongo",
	}

	for _, opt := range opts {
		if opt != nil {
			opt(inst)
		}
	}

	if err := viper.UnmarshalKey(inst.configKey, &inst.cfg); err != nil {
		return nil, err
	}

	inst.commandTree = tree.New(&tree.Node{
		Name:        inst.name,
		Description: "Open the vi-mongo terminal UI against a configured MongoDB server",
		Args: tree.Args{
			{
				Name:        "name",
				Description: "Profile name from the profiles config, resolved to its vi-mongo connection",
				Suggest: func(ctx context.Context, t tree.Root, r *readline.Readline) []suggest.Suggest {
					var ret []suggest.Suggest

					for name, profile := range inst.cfg.Profiles {
						ret = append(ret, suggest.Suggest{Text: name, Description: profile.Description})
					}

					return ret
				},
			},
		},
		Execute: inst.execute,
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

// Description returns the command's one-line description.
func (c *Command) Description() string {
	return c.commandTree.Node().Description
}

// Complete returns shell autocompletion suggestions for the current input.
func (c *Command) Complete(ctx context.Context, r *readline.Readline) []suggest.Suggest {
	return c.commandTree.Complete(ctx, r)
}

// Execute runs the vi-mongo terminal UI for the profile named in r's arguments.
func (c *Command) Execute(ctx context.Context, r *readline.Readline) error {
	return c.commandTree.Execute(ctx, r)
}

// Help returns the command's help text for the current input.
func (c *Command) Help(ctx context.Context, r *readline.Readline) string {
	return c.commandTree.Help(ctx, r)
}

// Describe implements the optional command.Describer interface, letting
// `posh agent catalog` describe this command's subtree.
func (c *Command) Describe(ctx context.Context) command.CommandInfo {
	return c.commandTree.Describe(ctx)
}

// Skill implements the optional command.Skiller interface. The rendered tree
// cannot show that this is a blocking full-screen TUI unusable unattended, that
// the URL only reaches vi-mongo through a connection that reads VI_MONGO_URL,
// or that `configDir` scopes vi-mongo's config file, which it rewrites.
func (c *Command) Skill(ctx context.Context, name string) string {
	return strings.ReplaceAll(skill, skillName, name)
}

// SkillMetadata implements the optional command.SkillMetadataer interface,
// supplying the frontmatter of this command's generated skill. The description
// names MongoDB concepts rather than the tool, since a caller asks about
// collections and documents without knowing which client is wired up.
func (c *Command) SkillMetadata(ctx context.Context, name string) command.SkillMetadata {
	return command.SkillMetadata{
		Description: "Use when inspecting or editing a MongoDB server - browsing databases, " +
			"collections or documents, running queries, or checking what a configured MongoDB " +
			"profile points at. Note the tool is an interactive terminal UI, so it cannot be " +
			"driven unattended.",
	}
}

// ------------------------------------------------------------------------------------------------
// ~ Private methods
// ------------------------------------------------------------------------------------------------

func (c *Command) execute(ctx context.Context, r *readline.Readline) error {
	name := r.Args().At(0)

	profile, err := c.cfg.Profile(name)
	if err != nil {
		return err
	}

	url := profile.URL

	if profile.URLForward != nil {
		if c.kubectl == nil {
			return errors.New("profile uses urlForward but no kubectl is configured (see CommandWithKubectl)")
		}

		cluster := c.kubectl.Cluster(util.Pick(profile.URLForward.Cluster != "", profile.URLForward.Cluster, name))
		if cluster == nil {
			return errors.New("no cluster found")
		}

		var (
			addr   string
			cancel context.CancelFunc
		)

		ctx, addr, cancel = cluster.PortForward(ctx, *profile.URLForward)
		defer cancel()

		if err := context.Cause(ctx); err != nil {
			return err
		}

		url = strings.ReplaceAll(util.Pick(url != "", url, defaultForwardURL), "{addr}", addr)
	}

	var envs []string
	if url != "" {
		envs = append(envs, fmt.Sprintf("%s=%s", URLEnv, url))
	}

	if dir := c.cfg.ConfigDir; dir != "" {
		// vi-mongo ignores a relative XDG_CONFIG_HOME, as the XDG spec requires.
		abs, err := filepath.Abs(dir)
		if err != nil {
			return err
		}

		envs = append(envs, fmt.Sprintf("XDG_CONFIG_HOME=%s", abs))
	}

	return shell.New(ctx, c.l, "vi-mongo").
		Args("--connection-name", shellQuote(util.Pick(profile.Connection != "", profile.Connection, name))).
		Args(r.Flags()...).
		Args(r.AdditionalArgs()...).
		Args(r.AdditionalFlags()...).
		Env(envs...).
		Run()
}

// shellQuote single-quotes s for `sh -c`, which shell.Run joins argv into, so a
// connection name with spaces or quotes stays one argument.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
