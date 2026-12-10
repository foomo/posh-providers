package sqlc

import (
	"context"
	_ "embed"
	"path"
	"strings"

	"github.com/foomo/posh-providers/pkg/git"
	"github.com/foomo/posh/pkg/cache"
	"github.com/foomo/posh/pkg/command"
	"github.com/foomo/posh/pkg/command/tree"
	"github.com/foomo/posh/pkg/env"
	"github.com/foomo/posh/pkg/log"
	"github.com/foomo/posh/pkg/prompt/goprompt"
	"github.com/foomo/posh/pkg/readline"
	"github.com/foomo/posh/pkg/shell"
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
	// Command is the posh command wrapping sqlc.
	Command struct {
		l           log.Logger
		cfg         Config
		name        string
		configKey   string
		cache       cache.Namespace
		commandTree tree.Root
	}
	// CommandOption configures a Command built by NewCommand.
	CommandOption func(*Command)
)

// ------------------------------------------------------------------------------------------------
// ~ Options
// ------------------------------------------------------------------------------------------------

// CommandWithName overrides the command's registered name, which defaults to
// "sqlc".
func CommandWithName(v string) CommandOption {
	return func(o *Command) {
		o.name = v
	}
}

// CommandWithConfigKey overrides the viper key the command's config is read
// from, which defaults to "sqlc".
func CommandWithConfigKey(v string) CommandOption {
	return func(o *Command) {
		o.configKey = v
	}
}

// ------------------------------------------------------------------------------------------------
// ~ Constructor
// ------------------------------------------------------------------------------------------------

// NewCommand builds the sqlc Command, unmarshalling its config from viper
// under configKey. It returns an error if that unmarshalling fails.
func NewCommand(l log.Logger, cache cache.Cache, opts ...CommandOption) (*Command, error) {
	inst := &Command{
		name:      "sqlc",
		configKey: "sqlc",
		l:         l.Named("sqlc"),
		cache:     cache.Get("sqlc"),
	}

	for _, opt := range opts {
		if opt != nil {
			opt(inst)
		}
	}

	if err := viper.UnmarshalKey(inst.configKey, &inst.cfg); err != nil {
		return nil, err
	}

	pathArgs := tree.Args{
		{
			Name:        "path",
			Description: "Path to a sqlc.yaml; every one found in the project if omitted",
			Optional:    true,
			Suggest:     inst.completePaths,
		},
	}

	inst.commandTree = tree.New(&tree.Node{
		Name:        inst.name,
		Description: "Run sqlc against the project's sqlc.yaml files",
		Nodes: []*tree.Node{
			{
				Name:        "compile",
				Args:        pathArgs,
				Description: "Statically check SQL for syntax and type errors",
				Execute:     inst.run,
			},
			{
				Name:        "generate",
				Args:        pathArgs,
				Description: "Generate source code from SQL",
				Execute:     inst.run,
			},
			{
				Name:        "diff",
				Args:        pathArgs,
				Description: "Compare generated code against what is on disk",
				Execute:     inst.run,
			},
			{
				Name:        "vet",
				Args:        pathArgs,
				Description: "Run configured lint rules against queries",
				Execute:     inst.run,
			},
		},
		Execute: inst.execute,
	})

	return inst, nil
}

// ------------------------------------------------------------------------------------------------
// ~ Public methods
// ------------------------------------------------------------------------------------------------

// Name returns the command's registered name.
func (c *Command) Name() string {
	return c.commandTree.Node().Name
}

// Description returns the command's one-line description.
func (c *Command) Description() string {
	return c.commandTree.Node().Description
}

// Complete returns shell completion suggestions for the current input.
func (c *Command) Complete(ctx context.Context, r *readline.Readline) []goprompt.Suggest {
	return c.commandTree.Complete(ctx, r)
}

// Execute runs the subcommand matching the current input.
func (c *Command) Execute(ctx context.Context, r *readline.Readline) error {
	return c.commandTree.Execute(ctx, r)
}

// Help returns the help text for the current input.
func (c *Command) Help(ctx context.Context, r *readline.Readline) string {
	return c.commandTree.Help(ctx, r)
}

// Describe implements the optional command.Describer interface, letting
// `posh agent catalog` describe this command's subtree.
func (c *Command) Describe(ctx context.Context) command.CommandInfo {
	return c.commandTree.Describe(ctx)
}

// Skill implements the optional command.Skiller interface. The rendered tree
// cannot show that `generate` overwrites sources for every sqlc.yaml when no
// path is given, that the root forwards unlisted subcommands, or that
// `--no-remote` is passed on every invocation.
func (c *Command) Skill(ctx context.Context, name string) string {
	return strings.ReplaceAll(skill, skillName, name)
}

// SkillMetadata implements the optional command.SkillMetadataer interface,
// supplying the frontmatter of this command's generated skill. The description
// names the artefacts - sqlc.yaml, .sql query files, generated db packages -
// because that is what a caller sees before knowing the generator's name.
func (c *Command) SkillMetadata(ctx context.Context, name string) command.SkillMetadata {
	return command.SkillMetadata{
		Description: "Use when working with SQL-generated database code - regenerating Go or " +
			"TypeScript from .sql query files after editing a query or schema, checking whether " +
			"the committed generated code is stale, or type-checking and linting queries. Also " +
			"for sqlc.yaml files and sqlc compile, generate, diff and vet errors.",
	}
}

// ------------------------------------------------------------------------------------------------
// ~ Private methods
// ------------------------------------------------------------------------------------------------

func (c *Command) run(ctx context.Context, r *readline.Readline) error {
	cmd := r.Args().At(0)

	var paths []string
	if r.Args().HasIndex(1) {
		paths = []string{r.Args().At(1)}
	} else {
		paths = c.paths(ctx)
	}

	c.l.Info("Running sqlc " + cmd + " ...")

	for _, value := range paths {
		c.l.Info("└ " + value)

		if out, err := shell.New(ctx, c.l, "sqlc", "--no-remote", cmd).
			Dir(path.Dir(value)).
			Args(r.AdditionalArgs()...).
			Env("SQLCCACHE=" + env.Path(c.cfg.CacheDir)).
			Env("SQLCTMPDIR=" + env.Path(c.cfg.TempDir)).
			Output(); err != nil {
			return errors.Wrap(err, string(out))
		}
	}

	return nil
}

func (c *Command) execute(ctx context.Context, r *readline.Readline) error {
	return shell.New(ctx, c.l, "sqlc", "--no-remote").
		Args(r.Args()...).
		Args(r.Flags()...).
		Args(r.AdditionalArgs()...).
		Env("SQLCCACHE=" + env.Path(c.cfg.CacheDir)).
		Env("SQLCTMPDIR=" + env.Path(c.cfg.TempDir)).
		Run()
}

func (c *Command) completePaths(ctx context.Context, t tree.Root, r *readline.Readline) []goprompt.Suggest {
	return suggests.List(c.paths(ctx))
}

//nolint:forcetypeassert
func (c *Command) paths(ctx context.Context) []string {
	return c.cache.Get("paths", func() any {
		if value, err := git.Find(ctx, ".", "sqlc.yaml"); err != nil {
			c.l.Debug("failed to walk files", err.Error())
			return nil
		} else {
			return value
		}
	}).([]string)
}
