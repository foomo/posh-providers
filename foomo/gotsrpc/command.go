package gotsrpc

import (
	"context"
	_ "embed"
	"os"
	"path"
	"strings"

	"github.com/foomo/posh-providers/pkg/git"
	"github.com/foomo/posh/pkg/cache"
	"github.com/foomo/posh/pkg/command"
	"github.com/foomo/posh/pkg/command/tree"
	"github.com/foomo/posh/pkg/log"
	"github.com/foomo/posh/pkg/prompt/goprompt"
	"github.com/foomo/posh/pkg/readline"
	"github.com/foomo/posh/pkg/shell"
	"github.com/foomo/posh/pkg/util/suggests"
	"github.com/pkg/errors"
)

//go:embed SKILL.md
var skill string

// skillName is the placeholder the embedded SKILL.md uses wherever the command's
// own name appears. Skill substitutes the name the command is registered under,
// which is not necessarily the default: a fragment hardcoding the default tells
// an agent to run a command the project may not have.
const skillName = "{{cmd}}"

// Command is the posh command.Command implementation that generates
// gotsrpc code.
type Command struct {
	l           log.Logger
	cache       cache.Namespace
	commandTree tree.Root
}

// ------------------------------------------------------------------------------------------------
// ~ Constructor
// ------------------------------------------------------------------------------------------------

// NewCommand builds a Command named "gotsrpc".
func NewCommand(l log.Logger, cache cache.Cache) *Command {
	inst := &Command{
		l:     l.Named("gotsrpc"),
		cache: cache.Get("gotsrpc"),
	}
	inst.commandTree = tree.New(&tree.Node{
		Name:        "gotsrpc",
		Description: "Generate gotsrpc code from gotsrpc.yml files",
		Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
			fs.Default().Bool("debug", false, "show debug output")
			return nil
		},
		Args: tree.Args{
			{
				Name:        "path",
				Description: "Path to a gotsrpc.yml file; every one found in the project if omitted",
				Optional:    true,
				Suggest:     inst.completePaths,
			},
		},
		Execute: inst.execute,
	})

	return inst
}

// ------------------------------------------------------------------------------------------------
// ~ Public methods
// ------------------------------------------------------------------------------------------------

// Name returns the name the command is registered under.
func (c *Command) Name() string {
	return c.commandTree.Node().Name
}

// Description returns the one-line description of the command.
func (c *Command) Description() string {
	return c.commandTree.Node().Description
}

// Complete returns shell completion suggestions for the current input.
func (c *Command) Complete(ctx context.Context, r *readline.Readline) []goprompt.Suggest {
	return c.commandTree.Complete(ctx, r)
}

// Validate rejects more than one path argument, or a path argument that is
// not an existing file.
func (c *Command) Validate(ctx context.Context, r *readline.Readline) error {
	switch {
	case r.Args().LenIs(0):
		return nil
	case r.Args().LenGt(1):
		return errors.New("too many arguments")
	}

	if info, err := os.Stat(r.Args().At(0)); err != nil || info.IsDir() {
		return errors.New("invalid [path] parameter")
	}

	return nil
}

// Execute runs the subcommand selected by the given input.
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
// cannot show that an omitted path regenerates from every gotsrpc.yml in the
// project, that doing so overwrites generated sources named only in those
// files, or that a forwarded flag has its leading "--" rewritten to "-".
func (c *Command) Skill(ctx context.Context, name string) string {
	return strings.ReplaceAll(skill, skillName, name)
}

// SkillMetadata implements the optional command.SkillMetadataer interface,
// supplying the frontmatter of this command's generated skill. The triggers name
// the client/server stubs and the drift between them, since that mismatch is
// what sends someone looking rather than the generator's name.
func (c *Command) SkillMetadata(ctx context.Context, name string) command.SkillMetadata {
	return command.SkillMetadata{
		Description: "Use when this project's generated RPC stubs need regenerating - after " +
			"changing a Go service interface or its types, or when the TypeScript client " +
			"and the Go server have drifted, a generated stub is missing a new method, or " +
			"generated code fails to compile. Also for gotsrpc.yml files.",
	}
}

// ------------------------------------------------------------------------------------------------
// ~ Private methods
// ------------------------------------------------------------------------------------------------

func (c *Command) execute(ctx context.Context, r *readline.Readline) error {
	var paths []string
	if r.Args().HasIndex(0) {
		paths = []string{r.Args().At(0)}
	} else {
		paths = c.paths(ctx)
	}

	flags := make([]string, len(r.Flags()))
	for i, flag := range r.Flags() {
		if after, ok := strings.CutPrefix(flag, "--"); ok {
			flags[i] = "-" + after
		} else {
			flags[i] = flag
		}
	}

	for _, value := range paths {
		c.l.Info("gotsrpc:", value)

		if out, err := shell.New(ctx, c.l, "gotsrpc").
			Args(flags...).
			Args(path.Base(value)).
			Args(r.AdditionalArgs()...).
			Dir(path.Dir(value)).
			Output(); err != nil {
			return errors.Wrap(err, string(out))
		}
	}

	return nil
}

func (c *Command) completePaths(ctx context.Context, t tree.Root, r *readline.Readline) []goprompt.Suggest {
	return suggests.List(c.paths(ctx))
}

//nolint:forcetypeassert
func (c *Command) paths(ctx context.Context) []string {
	return c.cache.Get("paths", func() any {
		if value, err := git.Find(ctx, ".", "gotsrpc.yml"); err != nil {
			c.l.Debug("failed to walk files", err.Error())
			return nil
		} else {
			return value
		}
	}).([]string)
}
