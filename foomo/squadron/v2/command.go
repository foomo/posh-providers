package squadron

import (
	"context"
	_ "embed"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/huh/v2"

	"github.com/foomo/posh-providers/kubernetes/kubectl"
	"github.com/foomo/posh-providers/slack-go/slack"
	"github.com/foomo/posh/pkg/agent"
	"github.com/foomo/posh/pkg/cache"
	"github.com/foomo/posh/pkg/command"
	"github.com/foomo/posh/pkg/command/tree"
	env2 "github.com/foomo/posh/pkg/env"
	"github.com/foomo/posh/pkg/log"
	"github.com/foomo/posh/pkg/prompt/goprompt"
	"github.com/foomo/posh/pkg/readline"
	"github.com/foomo/posh/pkg/shell"
	"github.com/foomo/posh/pkg/util/git"
	"github.com/foomo/posh/pkg/util/suggests"
	"github.com/pkg/errors"
	slackgo "github.com/slack-go/slack"
)

//go:embed SKILL.md
var skill string

// skillName is the placeholder the embedded SKILL.md uses wherever the command's
// own name appears. Skill substitutes the name the command is registered under,
// which is not necessarily the default: a fragment hardcoding the default tells
// an agent to run a command the project may not have.
const skillName = "{{cmd}}"

// All selects every squadron or unit, rather than a specific one.
const All = "all"

// Emitters supported by squadron emit.
const (
	emitterFlux         = "flux"
	emitterFluxUmbrella = "flux-umbrella"
)

type (
	// Command implements the posh squadron command, deploying and inspecting
	// squadron units across clusters and fleets.
	Command struct {
		l              log.Logger
		name           string
		bake           bool
		slack          *slack.Slack
		slackWebhookID string
		slackChannelID string
		cache          cache.Namespace
		kubectl        *kubectl.Kubectl
		squadron       *Squadron
		commandTree    tree.Root
		namespaceFn    NamespaceFn
	}
	// NamespaceFn returns the Kubernetes namespace to target for a given
	// cluster and fleet.
	NamespaceFn func(cluster, fleet string) string
	// CommandOption configures a Command via functional options passed to
	// NewCommand.
	CommandOption func(*Command)
)

// ------------------------------------------------------------------------------------------------
// ~ Options
// ------------------------------------------------------------------------------------------------

// CommandWithNamespaceFn sets the function used to derive the Kubernetes
// namespace from a cluster and fleet, overriding the default naming scheme.
func CommandWithNamespaceFn(v NamespaceFn) CommandOption {
	return func(o *Command) {
		o.namespaceFn = v
	}
}

// CommandWithSlack enables Slack deployment notifications, sent through v.
func CommandWithSlack(v *slack.Slack) CommandOption {
	return func(o *Command) {
		o.slack = v
	}
}

// CommandWithName sets the name the command is registered under, overriding
// the default "squadron".
func CommandWithName(v string) CommandOption {
	return func(o *Command) {
		o.name = v
	}
}

// CommandWithBake uses `docker buildx bake` instead of `build` for the
// build/push subcommands when v is true.
func CommandWithBake(v bool) CommandOption {
	return func(o *Command) {
		o.bake = v
	}
}

// CommandWithSlackChannelID sets the Slack channel ID to notify, overriding
// the default "squadron".
func CommandWithSlackChannelID(v string) CommandOption {
	return func(o *Command) {
		o.slackChannelID = v
	}
}

// CommandWithSlackWebhookID sets the Slack webhook ID to notify instead of a
// channel.
func CommandWithSlackWebhookID(v string) CommandOption {
	return func(o *Command) {
		o.slackWebhookID = v
	}
}

// ------------------------------------------------------------------------------------------------
// ~ Constructor
// ------------------------------------------------------------------------------------------------

// NewCommand builds the squadron Command, wiring in squadron, kubectl and the
// given options.
func NewCommand(l log.Logger, squadron *Squadron, kubectl *kubectl.Kubectl, cache cache.Cache, opts ...CommandOption) *Command {
	inst := &Command{
		l:              l,
		name:           "squadron",
		kubectl:        kubectl,
		squadron:       squadron,
		slackChannelID: "squadron",
		namespaceFn: func(cluster, fleet string) string {
			if fleet == "default" {
				return "{{ .Squadron }}"
			} else {
				return fmt.Sprintf("%s-{{ .Squadron }}", fleet)
			}
		},
	}

	for _, opt := range opts {
		if opt != nil {
			opt(inst)
		}
	}

	inst.l = l.Named(inst.name)
	inst.cache = cache.Get(inst.name)

	unitsArg := &tree.Arg{
		Name:        "unit",
		Description: "Unit within the squadron to target; repeatable, omit for all units",
		Repeat:      true,
		Optional:    true,
		Suggest: func(ctx context.Context, t tree.Root, r *readline.Readline) []goprompt.Suggest {
			cluster := r.Args().At(0)
			fleet := r.Args().At(1)
			squadron := r.Args().At(2)
			//nolint:forcetypeassert
			return inst.cache.Get(fmt.Sprintf("units-%s-%s-%s", squadron, cluster, fleet), func() any {
				if value, err := inst.squadron.ListUnits(ctx, squadron, cluster, fleet, true); err != nil {
					return []goprompt.Suggest{}
				} else {
					return suggests.List(value)
				}
			}).([]goprompt.Suggest)
		},
	}
	slackFlag := func(fs *readline.FlagSets) {
		if inst.slack != nil {
			fs.Internal().Bool("slack", false, "send slack notification")
		}
	}
	profileFlag := func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
		if r.Args().HasIndex(0) {
			fs.Internal().String("profile", "", "Profile to use.")

			if err := fs.Internal().SetValues("profile", inst.kubectl.Cluster(r.Args().At(0)).Profiles(ctx)...); err != nil {
				return err
			}
		}

		return nil
	}
	commonFlags := func(fs *readline.FlagSets) error {
		fs.Internal().Bool("no-override", false, "ignore override files")
		fs.Default().Bool("debug", inst.l.IsLevel(log.LevelTrace), "set debug level")
		fs.Default().String("format", "", "output format: text or json (default: json when run by a coding agent, otherwise text)")

		return fs.Default().SetValues("format", "text", "json")
	}

	clusterValues := func(ctx context.Context, r *readline.Readline) []goprompt.Suggest {
		var ret []string

		for _, cluster := range inst.kubectl.Clusters() {
			if _, ok := inst.squadron.cfg.Cluster(cluster.Name()); ok {
				ret = append(ret, cluster.Name())
			}
		}

		return suggests.List(ret)
	}

	squadronCmds := tree.Nodes{
		{
			Name:        "config",
			Description: "View generated squadron config",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Bool("no-render", false, "don't render the config template")
				fs.Default().Bool("raw", false, "print raw output without highlighting")
				fs.Default().String("tags", "", "list of tags to include or exclude")
				fs.Default().String("output", "", "path to write the output to")

				return nil
			},
			Execute: inst.execute,
		},
		{
			Name:        "diff",
			Description: "Shows the diff between the installed and local chart",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Int64("parallel", 1, "number of parallel processes")
				fs.Default().String("tags", "", "list of tags to include or exclude")
				fs.Default().Bool("raw", false, "print raw output without highlighting")
				fs.Default().Bool("full", false, "show the full manifests instead of only the changed lines")
				fs.Internal().String("tag", "", "image tag")

				if err := profileFlag(ctx, r, fs); err != nil {
					return err
				}

				return nil
			},
			Execute: inst.execute,
		},
		{
			Name:        "down",
			Description: "Uninstalls the squadron chart",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				slackFlag(fs)

				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Int64("parallel", 1, "number of parallel processes")
				fs.Default().String("tags", "", "list of tags to include or exclude")

				if err := profileFlag(ctx, r, fs); err != nil {
					return err
				}

				return nil
			},
			Execute: inst.execute,
		},
		{
			Name:        "emit",
			Description: "Render units as resources for a GitOps tool and optionally build and push",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().String("emitter", emitterFlux, "emitter to render the units for: flux (one artifact per unit) or flux-umbrella (the objects that pull in the unit artifacts)")
				fs.Default().String("emitter-namespace", "", "namespace of the emitted objects (default: flux.namespace from the config, else flux-system)")
				fs.Default().Bool("emitter-flux-reconcile", false, "after the push, reconcile with source: flux the umbrella Kustomization of each unit, flux-umbrella the flux-operator sync Kustomization; needs cluster access")
				fs.Default().Bool("raw", false, "print raw output without highlighting")
				fs.Default().String("tags", "", "list of tags to include or exclude")
				fs.Default().String("output", "", "path to write the output to")
				fs.Default().Bool("push", false, "flux: push images, then each unit's objects to its flux.tags refs; flux-umbrella: push the umbrella to flux.umbrella.tags")
				fs.Default().Int64("parallel", 1, "number of parallel processes")
				// internal
				fs.Internal().Bool("build", false, "build image")
				fs.Internal().String("tag", "", "image tag")
				fs.Internal().StringSlice("push-args", nil, "additional docker push args")
				fs.Internal().StringSlice("build-args", nil, "additional docker buildx build args")
				fs.Internal().StringSlice("emitter-push-args", nil, "additional emitter push args (flux push artifact)")

				// --emitter-flux-reconcile talks to the cluster
				if err := profileFlag(ctx, r, fs); err != nil {
					return err
				}

				return fs.Default().SetValues("emitter", emitterFlux, emitterFluxUmbrella)
			},
			Execute: inst.execute,
		},
		{
			Name:        "list",
			Description: "List squadron units",
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Bool("with-tags", false, "include tags")
				fs.Default().Bool("with-charts", false, "include charts")
				fs.Default().Bool("with-priority", false, "include priorities")
				fs.Default().Bool("with-builds", false, "include builds")
				fs.Default().Bool("with-bakes", false, "include bakes")
				fs.Default().String("tags", "", "list of tags to include or exclude")

				return nil
			},
			Execute: inst.execute,
		},
		{
			Name:        "schema",
			Description: "Generate json schema",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Bool("raw", false, "print raw output without highlighting")
				fs.Default().String("tags", "", "list of tags to include or exclude")
				fs.Default().String("output", "", "path to write the output to")

				return nil
			},
			Execute: inst.execute,
		},
		{
			Name:        "push",
			Description: "Push squadron units",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Int64("parallel", 1, "number of parallel processes")
				fs.Default().String("tags", "", "list of tags to include or exclude")
				// build args
				fs.Internal().Bool("build", false, "build image")
				fs.Internal().String("tag", "", "image tag")
				fs.Internal().StringSlice("push-args", nil, "additional docker push args")
				fs.Internal().StringSlice("build-args", nil, "additional docker buildx build args")

				return nil
			},
			Execute: inst.execute,
		},
		{
			Name:        "rollback",
			Description: "Roll back the squadron chart",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				slackFlag(fs)

				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Int64("parallel", 1, "number of parallel processes")
				fs.Default().String("revision", "", "revision number to rollback to")
				fs.Default().String("tags", "", "list of tags to include or exclude")

				if err := profileFlag(ctx, r, fs); err != nil {
					return err
				}

				return nil
			},
			Execute: inst.execute,
		},
		{
			Name:        "status",
			Description: "Display the status of the units",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Int64("parallel", 1, "number of parallel processes")
				fs.Default().String("tags", "", "list of tags to include or exclude")

				if err := profileFlag(ctx, r, fs); err != nil {
					return err
				}

				return nil
			},
			Execute: inst.execute,
		},
		{
			Name:        "template",
			Description: "Render chart templates locally and display the output",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Bool("raw", false, "print raw output without highlighting")
				fs.Default().Int64("parallel", 1, "number of parallel processes")
				fs.Default().String("tags", "", "list of tags to include or exclude")
				fs.Default().String("output", "", "path to write the output to")
				fs.Internal().String("tag", "", "image tag")

				return nil
			},
			Execute: inst.execute,
		},
		{
			Name:        "up",
			Description: "Installs a squadron chart",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				slackFlag(fs)

				if err := commonFlags(fs); err != nil {
					return err
				}

				if err := profileFlag(ctx, r, fs); err != nil {
					return err
				}

				fs.Default().Bool("push", false, "push image")
				fs.Default().Int64("parallel", 1, "number of parallel processes")
				fs.Default().String("tags", "", "list of tags to include or exclude")
				// internal
				fs.Internal().Bool("build", false, "build image")
				fs.Internal().String("tag", "", "image tag")
				fs.Internal().StringSlice("push-args", nil, "additional docker push args")
				fs.Internal().StringSlice("build-args", nil, "additional docker buildx build args")
				fs.Internal().Bool("create-namespace", false, "create namespace if not exist")

				return nil
			},
			Execute: inst.execute,
		},
	}

	if inst.bake {
		squadronCmds = append(squadronCmds, &tree.Node{
			Name:        "build",
			Description: "Bake or rebake squadron units",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Bool("push", false, "push image")
				fs.Default().Int64("parallel", 1, "number of parallel processes")
				fs.Default().String("tags", "", "list of tags to include or exclude")
				fs.Default().String("output", "", "path to write the output to")
				// bake args
				fs.Internal().StringSlice("push-args", nil, "additional docker push args")
				fs.Internal().StringSlice("build-args", nil, "additional docker buildx bake args")
				fs.Internal().String("tag", "", "image tag")

				return nil
			},
			Execute: inst.execute,
		})
	} else {
		squadronCmds = append(squadronCmds, &tree.Node{
			Name:        "build",
			Description: "Build or rebuild squadron units",
			Args:        tree.Args{unitsArg},
			Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
				if err := commonFlags(fs); err != nil {
					return err
				}

				fs.Default().Bool("push", false, "push image")
				fs.Default().Int64("parallel", 1, "number of parallel processes")
				fs.Default().String("tags", "", "list of tags to include or exclude")
				// build args
				fs.Internal().StringSlice("push-args", nil, "additional docker push args")
				fs.Internal().StringSlice("build-args", nil, "additional docker buildx build args")
				fs.Internal().String("tag", "", "image tag")

				return nil
			},
			Execute: inst.execute,
		})
	}

	inst.commandTree = tree.New(&tree.Node{
		Name:        inst.name,
		Description: "Manage your squadron",
		Nodes: tree.Nodes{
			{
				Name:        "cluster",
				Description: "Cluster to operate on",
				Values:      clusterValues,
				Nodes: tree.Nodes{
					{
						Name:        "fleet",
						Description: "Fleet within the selected cluster",
						Values: func(ctx context.Context, r *readline.Readline) []goprompt.Suggest {
							var ret []string
							if cluster, ok := inst.squadron.cfg.Cluster(r.Args().At(0)); ok {
								ret = cluster.Fleets
							}

							return suggests.List(ret)
						},
						Nodes: tree.Nodes{
							{
								Name:        "squadron",
								Description: "Squadron to operate on, or 'all'",
								Values: func(ctx context.Context, r *readline.Readline) []goprompt.Suggest {
									if value, err := inst.squadron.List(); err != nil {
										inst.l.Debug(err.Error())
										return nil
									} else {
										return suggests.List(append(value, All))
									}
								},
								Nodes: squadronCmds,
							},
						},
					},
				},
			},
		},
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

// Description returns the command's top-level description.
func (c *Command) Description() string {
	return c.commandTree.Node().Description
}

// Describe implements the optional command.Describer interface, letting
// `posh agent catalog` describe this command's subtree.
func (c *Command) Describe(ctx context.Context) command.CommandInfo {
	return c.commandTree.Describe(ctx)
}

// Skill implements the optional command.Skiller interface. The catalog shows
// three placeholders in a row and cannot show that each is resolved against
// the one before it, nor that the mutating verbs are refused under an agent.
func (c *Command) Skill(ctx context.Context, name string) string {
	return strings.ReplaceAll(skill, skillName, name)
}

// SkillMetadata implements the optional command.SkillMetadataer interface,
// supplying the frontmatter of this command's generated skill. The description
// names the deploy verbs and the helm-chart vocabulary rather than the tool,
// because a request to deploy or roll back rarely names squadron at all.
func (c *Command) SkillMetadata(ctx context.Context, name string) command.SkillMetadata {
	return command.SkillMetadata{
		Description: "Use when deploying to or inspecting a Kubernetes cluster in this " +
			"project - installing, uninstalling or rolling back a release, diffing the " +
			"installed chart against local, rendering chart templates, checking release " +
			"status, or building and pushing the service images a deploy needs. Also for " +
			"squadron.yaml files, squadrons, units and fleets.",
	}
}

// Complete returns completion suggestions for the current readline input.
func (c *Command) Complete(ctx context.Context, r *readline.Readline) []goprompt.Suggest {
	return c.commandTree.Complete(ctx, r)
}

// Execute runs the subcommand selected by the current readline input.
func (c *Command) Execute(ctx context.Context, r *readline.Readline) error {
	return c.commandTree.Execute(ctx, r)
}

// Help returns the help text for the current readline input.
func (c *Command) Help(ctx context.Context, r *readline.Readline) string {
	return c.commandTree.Help(ctx, r)
}

// ------------------------------------------------------------------------------------------------
// ~ Private methods
// ------------------------------------------------------------------------------------------------

func (c *Command) execute(ctx context.Context, r *readline.Readline) error {
	var env []string

	fs := r.FlagSets().Default()
	ifs := r.FlagSets().Internal()
	passFlags := []string{"--"}
	cluster, fleet, squadron, cmd, units := r.Args()[0], r.Args()[1], r.Args()[2], r.Args()[3], r.Args()[4:]

	cfgCluster, ok := c.squadron.Cluster(cluster)
	if !ok {
		return errors.New("cluster configuration not found")
	}

	// retrieve flags
	tag, _ := ifs.GetString("tag")
	tags, _ := fs.GetString("tags")
	noOverride := log.MustGet(ifs.GetBool("no-override"))(c.l)

	pushArgs, _ := ifs.GetStringSlice("push-args")
	emitterPushArgs, _ := ifs.GetStringSlice("emitter-push-args")
	withBuild, _ := ifs.GetBool("build")
	buildArgs, _ := ifs.GetStringSlice("build-args")
	emitter, _ := fs.GetString("emitter")

	// try retrieve profile
	profile, _ := ifs.GetString("profile")

	if cmd == "build" && c.bake {
		cmd = "bake"
	}

	{ // handle pass through flags
		// the flux-umbrella emitter references no charts and refuses passthrough args
		if slices.Contains([]string{"up", "diff", "template", "emit"}, cmd) && (cmd != "emit" || emitter != emitterFluxUmbrella) {
			passFlags = append(passFlags, "--set", "global.foomo.squadron.fleet="+fleet)
		}

		if slices.Contains([]string{"up"}, cmd) {
			if log.MustGet(ifs.GetBool("create-namespace"))(c.l) {
				passFlags = append(passFlags, "--create-namespace")
			}
		}
	}

	{ // handle env
		env = append(env, fmt.Sprintf("FLEET=%s", fleet))
		if tag != "" {
			env = append(env, fmt.Sprintf("TAG=%q", tag))
		}

		env = append(env,
			c.kubectl.Cluster(cluster).Env(profile),
			fmt.Sprintf("GIT_DIR=%s", env2.ProjectRoot()),
		)
	}

	// emit --push publishes an artifact that a GitOps tool deploys, and --emitter-flux-reconcile
	// applies it at once, so both need the same confirmation.
	emitPush, _ := fs.GetBool("push")
	emitReconcile, _ := fs.GetBool("emitter-flux-reconcile")

	if (slices.Contains([]string{"up", "down", "rollback"}, cmd) || (cmd == "emit" && (emitPush || emitReconcile))) && cfgCluster.Confirm {
		// This project marked the cluster as requiring confirmation, and an
		// agent has no terminal to confirm on. Refusing is the safe reading:
		// treating agent mode as consent would silently invert the request for
		// exactly the clusters someone singled out as needing a human.
		if agent.IsAgentMode() {
			return errors.Errorf("%q requires interactive confirmation against '%s:%s'; run it in an interactive shell", cmd, cluster, fleet)
		}

		var result bool

		confirm := huh.NewConfirm().
			Title(fmt.Sprintf("Are you sure you want to run the command against: '%s:%s'?", cluster, fleet)).
			Value(&result)
		if err := huh.NewForm(huh.NewGroup(confirm)).RunWithContext(ctx); errors.Is(err, huh.ErrUserAborted) {
			return nil
		} else if err != nil {
			return err
		} else if !result {
			return nil
		}
	}

	sh := shell.New(ctx, c.l, "squadron", cmd).
		Args("--file", strings.Join(c.squadron.GetFiles("", cluster, fleet, !noOverride), ",")).
		Dir(c.squadron.cfg.Path).
		Env(env...)

	if squadron != All {
		sh.Args(squadron).Args(units...)
	}

	flags := r.FlagSets().Default().Args()
	if slices.Contains([]string{"up", "diff", "down", "rollback", "status", "template", "emit"}, cmd) {
		flags = append(flags, "--namespace", c.namespaceFn(cluster, fleet))
	}

	// squadron requires --emitter; pass the default when it was not set
	if cmd == "emit" && !fs.Changed("emitter") {
		flags = append(flags, "--emitter", emitter)
	}

	for _, arg := range emitterPushArgs {
		flags = append(flags, "--emitter-push-args", strconv.Quote(arg))
	}

	for _, arg := range pushArgs {
		flags = append(flags, "--push-args", strconv.Quote(arg))
	}

	if withBuild {
		if c.bake {
			flags = append(flags, "--bake")
		} else {
			flags = append(flags, "--build")
		}
	}

	for _, arg := range buildArgs {
		if c.bake {
			flags = append(flags, "--bake-args", strconv.Quote(arg))
		} else {
			flags = append(flags, "--build-args", strconv.Quote(arg))
		}
	}

	if r.AdditionalArgs().Len() > 1 {
		passFlags = append(passFlags, r.AdditionalArgs().From(1)...)
	}

	if err := sh.
		Args(flags...).
		Args(fs.Visited().Args()...).
		Args(passFlags...).
		Run(); err != nil {
		return errors.Wrap(err, "failed to execute squadron")
	}

	{ // handle notification
		if ok, _ := ifs.GetBool("slack"); cfgCluster.Notify || ok {
			if err := c.notify(ctx, cmd, cluster, fleet, squadron, tag, tags, units); err != nil {
				c.l.Warn("failed to send notification:", err.Error())
			}
		}
	}

	return nil
}

func (c *Command) notify(ctx context.Context, cmd, cluster, fleet, squadron, tag, tags string, units []string) error {
	if tag == "" {
		tag = "latest"
	}

	user, err := git.ConfigUserName(ctx, c.l)
	if err != nil {
		c.l.Debug("failed to get git user:", err.Error())

		user = "unknown"
	}

	ref, err := git.Ref(ctx, c.l)
	if err != nil {
		c.l.Debug("failed to get git ref:", err.Error())

		ref = "unknown"
	}

	var msg *slackgo.SectionBlock

	switch cmd {
	case "up":
		switch {
		case tags != "":
			str := make([]string, 0, len(units))
			for v := range strings.SplitSeq(tags, ",") {
				str = append(str, "- "+v)
			}

			msg = c.slack.MarkdownSection(fmt.Sprintf("🏷️ Tag deployment to *%s* | *%s* _(%s)_\n\n```\n%s\n```\n", cluster, fleet, tag, strings.Join(str, "\n")))
		case squadron == All:
			msg = c.slack.MarkdownSection(fmt.Sprintf("🚢 Full deployment to *%s* | *%s* _(%s)_", cluster, fleet, tag))
		case len(units) == 0:
			msg = c.slack.MarkdownSection(fmt.Sprintf("🛥 Deployment to *%s*\n\n- %s.all | *%s* _(%s)_\n", cluster, squadron, fleet, tag))
		default:
			str := make([]string, 0, len(units))
			for _, v := range units {
				str = append(str, "- "+squadron+"."+v)
			}

			msg = c.slack.MarkdownSection(fmt.Sprintf("🛶 Deployment to *%s* | *%s* _(%s)_\n\n```\n%s\n```\n", cluster, fleet, tag, strings.Join(str, "\n")))
		}
	case "down":
		switch {
		case tags != "":
			str := make([]string, 0, len(units))
			for v := range strings.SplitSeq(tags, ",") {
				str = append(str, "- "+v)
			}

			msg = c.slack.MarkdownSection(fmt.Sprintf("💀️ Tag uninstallation of *%s* | *%s*\n\n```\n%s\n```\n", cluster, fleet, strings.Join(str, "\n")))
		case squadron == All:
			msg = c.slack.MarkdownSection(fmt.Sprintf("🪦 Full uninstallation of *%s* | *%s*", cluster, fleet))
		case len(units) == 0:
			msg = c.slack.MarkdownSection(fmt.Sprintf("💀 Uninstalling from *%s*\n\n- %s.all | *%s*\n", cluster, squadron, fleet))
		default:
			str := make([]string, 0, len(units))
			for _, unit := range units {
				str = append(str, "- "+squadron+"."+unit)
			}

			msg = c.slack.MarkdownSection(fmt.Sprintf("🗑 Uninstalling from *%s* | *%s*\n\n```\n%s\n```\n", cluster, fleet, strings.Join(str, "\n")))
		}
	case "rollback":
		switch {
		case tags != "":
			str := make([]string, 0, len(units))
			for v := range strings.SplitSeq(tags, ",") {
				str = append(str, "- "+v)
			}

			msg = c.slack.MarkdownSection(fmt.Sprintf("⏪ Tag roll back of *%s* | *%s*\n\n```\n%s\n```\n", cluster, fleet, strings.Join(str, "\n")))
		case squadron == "all":
			msg = c.slack.MarkdownSection(fmt.Sprintf("⏬ Full roll back of *%s* | *%s*", cluster, fleet))
		case len(units) == 0:
			msg = c.slack.MarkdownSection(fmt.Sprintf("⏪ Rollback in *%s*\n\n- %s.all | *%s*\n", cluster, squadron, fleet))
		default:
			str := make([]string, 0, len(units))
			for _, unit := range units {
				str = append(str, "- "+squadron+"."+unit)
			}

			msg = c.slack.MarkdownSection(fmt.Sprintf("🔙 Rollback in *%s* | *%s*\n\n```\n%s\n```\n", cluster, fleet, strings.Join(str, "\n")))
		}
	default:
		c.l.Debug("skipping notification for cmd:", cmd)
		return nil
	}

	blocks := []slackgo.Block{
		msg,
		slackgo.NewContextBlock("", slackgo.NewTextBlockObject("mrkdwn", ref+" by "+user, false, false)),
		c.slack.DividerSection(),
	}

	switch {
	case c.slackWebhookID != "":
		return c.slack.SendWebhook(ctx, c.slackWebhookID, blocks)
	case c.slackChannelID != "":
		return c.slack.Send(
			ctx,
			c.slack.Channel(c.slackChannelID),
			slackgo.MsgOptionCompose(slackgo.MsgOptionBlocks(blocks...)),
		)
	default:
		c.l.Debug("missing webhook or channel id")
		return nil
	}
}
