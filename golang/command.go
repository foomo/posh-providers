package golang

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/foomo/go/options"
	"github.com/foomo/posh-providers/pkg/ui"
	"github.com/foomo/posh/pkg/cache"
	"github.com/foomo/posh/pkg/command"
	"github.com/foomo/posh/pkg/command/tree"
	"github.com/foomo/posh/pkg/exec"
	"github.com/foomo/posh/pkg/git"
	"github.com/foomo/posh/pkg/log"
	"github.com/foomo/posh/pkg/prompt/suggest"
	"github.com/foomo/posh/pkg/readline"
	"github.com/foomo/posh/pkg/shell"
	"github.com/foomo/posh/pkg/util/suggests"
	"golang.org/x/sync/errgroup"
	"k8s.io/utils/env"
)

//go:embed SKILL.md
var skill string

// skillName is the placeholder the embedded SKILL.md uses wherever the command's
// own name appears. Skill substitutes the name the command is registered under,
// which is not necessarily the default: a fragment hardcoding the default tells
// an agent to run a command the project may not have.
const skillName = "{{cmd}}"

// Command is the posh "go" command, covering go build/test/fuzz/bench, go
// mod, go work, go generate, golangci-lint and cache maintenance.
type Command struct {
	l                log.Logger
	cache            cache.Namespace
	commandTree      tree.Root
	execGolangciLint exec.CommandProvider
}

// ------------------------------------------------------------------------------------------------
// ~ Options
// ------------------------------------------------------------------------------------------------

// CommandWithExecGolangciLint overrides how the golangci-lint binary is
// invoked, e.g. to point at a wrapped or ownbrew-managed copy.
func CommandWithExecGolangciLint(v exec.CommandProvider) options.Option[*Command] {
	return func(c *Command) {
		c.execGolangciLint = v
	}
}

// ------------------------------------------------------------------------------------------------
// ~ Constructor
// ------------------------------------------------------------------------------------------------

// NewCommand creates a Command registered as "go". Build tags default to the
// GO_BUILD_TAGS environment variable, falling back to "safe".
func NewCommand(l log.Logger, cache cache.Cache, opts ...options.Option[*Command]) *Command {
	inst := &Command{
		l:     l.Named("go"),
		cache: cache.Get("go"),
		execGolangciLint: func(ctx context.Context, args ...string) *exec.Command {
			return exec.NewCommand(ctx, "golangci-lint", args...)
		},
	}

	options.Apply(inst, opts...)

	pathModArg := &tree.Arg{
		Name:        "path",
		Description: "Module directory; every directory containing a go.mod if omitted",
		Optional:    true,
		Suggest: func(ctx context.Context, p tree.Root, r *readline.Readline) []suggest.Suggest {
			return inst.completePaths(ctx, "go.mod", true)
		},
	}

	pathGenerateArg := &tree.Arg{
		Name:        "path",
		Description: "generate.go file; every generate.go in the project if omitted",
		Optional:    true,
		Suggest: func(ctx context.Context, p tree.Root, r *readline.Readline) []suggest.Suggest {
			return inst.completePaths(ctx, "generate.go", false)
		},
	}

	inst.commandTree = tree.New(&tree.Node{
		Name:        "go",
		Description: "Go related tasks",
		Nodes: tree.Nodes{
			{
				Name:        "mod",
				Description: "Run go mod commands",
				Nodes: tree.Nodes{
					{
						Name:        "tidy",
						Description: "Run go mod tidy",
						Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
							fs.Internal().Int("parallel", 0, "Number of parallel processes")
							return nil
						},
						Args:    []*tree.Arg{pathModArg},
						Execute: inst.modTidy,
					},
					{
						Name:        "download",
						Description: "Run go mod download",
						Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
							fs.Internal().Int("parallel", 0, "Number of parallel processes")
							return nil
						},
						Args:    []*tree.Arg{pathModArg},
						Execute: inst.modDownload,
					},
					{
						Name:        "outdated",
						Description: "List available dependency updates",
						Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
							fs.Internal().Int("parallel", 0, "Number of parallel processes")
							fs.Internal().String("cooldown", "7d", "Only consider versions published at least this long ago")
							fs.Internal().String("ignore", "", "Ignore modules matching the given regular expression")
							fs.Internal().Bool("no-major", false, "Disable checking for major version updates")
							fs.Internal().Bool("verbose", false, "Verbose mode")

							return nil
						},
						Args:    []*tree.Arg{pathModArg},
						Execute: inst.modOutdated,
					},
					{
						Name:        "upgrade",
						Description: "Upgrade dependencies interactively (or all with --force)",
						Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
							fs.Internal().Int("parallel", 0, "Number of parallel processes")
							fs.Internal().String("cooldown", "7d", "Only consider versions published at least this long ago")
							fs.Internal().String("ignore", "", "Ignore modules matching the given regular expression")
							fs.Internal().Bool("no-major", false, "Disable checking for major version updates")
							fs.Internal().Bool("verbose", false, "Verbose mode")
							fs.Internal().Bool("force", false, "Upgrade all modules in non-interactive mode")

							return nil
						},
						Args:    []*tree.Arg{pathModArg},
						Execute: inst.modUpgrade,
					},
				},
			},
			{
				Name:        "work",
				Description: "Manage go.work file",
				Nodes: tree.Nodes{
					{
						Name:        "init",
						Description: "Generate go.work file",
						Execute:     inst.workInit,
					},
					{
						Name:        "sync",
						Description: "Sync go.work file",
						Execute:     inst.workSync,
					},
					{
						Name:        "use",
						Description: "Add go.work entry",
						Args: []*tree.Arg{
							{
								Name:        "path",
								Description: "Module directory to add to go.work; not completed",
								Suggest:     nil,
							},
						},
						Execute: inst.workUse,
					},
				},
			},
			{
				Name:        "generate",
				Description: "Run go generate",
				Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
					fs.Internal().Int("parallel", 0, "Number of parallel processes")
					return nil
				},
				Args:    []*tree.Arg{pathGenerateArg},
				Execute: inst.generate,
			},
			{
				Name:        "clean",
				Description: "Clean go and golangci-lint caches",
				Nodes: tree.Nodes{
					{
						Name:        "lint",
						Description: "Delete the golangci-lint cache",
						Execute:     inst.cleanLintCache,
					},
					{
						Name:        "build",
						Description: "Delete the go build cache (go clean -cache)",
						Execute:     inst.cleanBuildCache,
					},
					{
						Name:        "mod",
						Description: "Delete the shared module download cache (go clean -modcache)",
						Execute:     inst.cleanModCache,
					},
					{
						Name:        "fuzz",
						Description: "Delete the fuzz corpus cache (go clean -fuzzcache)",
						Execute:     inst.cleanFuzzCache,
					},
					{
						Name:        "test",
						Description: "Delete the cached test results (go clean -testcache)",
						Execute:     inst.cleanTestCache,
					},
				},
			},
			{
				Name:        "lint",
				Description: "Run golangci lint",
				Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
					fs.Default().Duration("timeout", 0, "Timeout for total work")
					fs.Default().Bool("fast-only", false, "Run only fast linters from enabled linters set")
					fs.Default().Bool("new", false, "Show only new issues")
					fs.Default().Bool("fix", false, "Fix found issue")
					fs.Default().String("out-format", "", "Formats of output")
					fs.Default().Int("concurrency", 0, "Number of CPUs to use")
					fs.Default().StringSlice("build-tags", []string{"safe"}, "Build tag")

					fs.Internal().Int("parallel", 0, "Number of parallel processes")

					return nil
				},
				Args:    []*tree.Arg{pathModArg},
				Execute: inst.lint,
			},
			{
				Name:        "test",
				Description: "Run go test",
				Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
					if err := goTestFlags(fs); err != nil {
						return err
					}

					fs.Default().Bool("short", false, "Tell long-running tests to shorten their run time")
					fs.Default().Bool("failfast", false, "Do not start new tests after the first test failure")
					fs.Default().Bool("cover", false, "Enable coverage analysis")
					fs.Default().String("coverprofile", "", "Write a coverage profile to the file")
					fs.Default().String("shuffle", "", "Randomize the execution order of tests (off, on or a seed)")

					return fs.Default().SetValues("shuffle", "on", "off")
				},
				Args: []*tree.Arg{
					pathModArg,
					{
						Name:        "package",
						Description: "Package within the module; ./... in every module if omitted",
						Optional:    true,
						Suggest: func(ctx context.Context, p tree.Root, r *readline.Readline) []suggest.Suggest {
							return inst.completeTestPackages(ctx, r.Args().At(1))
						},
					},
					{
						Name:        "test",
						Description: "Single test to run; every test in the package if omitted",
						Optional:    true,
						Suggest: func(ctx context.Context, p tree.Root, r *readline.Readline) []suggest.Suggest {
							return inst.completeTests(ctx, r.Args().At(1), r.Args().At(2))
						},
					},
				},
				Execute: inst.test,
			},
			{
				Name:        "fuzz",
				Description: "Run go test fuzzing",
				Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
					if err := goTestFlags(fs); err != nil {
						return err
					}

					fs.Default().String("fuzztime", "", "Time or iterations to fuzz for, e.g. 30s or 1000x")
					fs.Default().String("fuzzminimizetime", "", "Time or iterations to minimize a failing input for")

					return fs.Default().SetValues("fuzztime", "10s", "30s", "1m", "5m")
				},
				Args: []*tree.Arg{
					pathModArg,
					{
						Name:        "package",
						Description: "Package within the module; ./... in every module if omitted",
						Optional:    true,
						Suggest: func(ctx context.Context, p tree.Root, r *readline.Readline) []suggest.Suggest {
							return inst.completeTestPackages(ctx, r.Args().At(1))
						},
					},
					{
						Name:        "fuzz",
						Description: "Fuzz target to fuzz; omitted only replays the existing corpus",
						Optional:    true,
						Suggest: func(ctx context.Context, p tree.Root, r *readline.Readline) []suggest.Suggest {
							return inst.completeFuzz(ctx, r.Args().At(1), r.Args().At(2))
						},
					},
				},
				Execute: inst.fuzz,
			},
			{
				Name:        "bench",
				Description: "Run go test benchmarks",
				Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
					if err := goTestFlags(fs); err != nil {
						return err
					}

					fs.Default().String("benchtime", "", "Time or iterations per benchmark, e.g. 1s or 100x")
					fs.Default().Bool("benchmem", false, "Print memory allocation statistics")
					fs.Default().String("cpu", "", "Comma separated GOMAXPROCS values to run with")

					return fs.Default().SetValues("benchtime", "1s", "5s", "100x", "1000x")
				},
				Args: []*tree.Arg{
					pathModArg,
					{
						Name:        "package",
						Description: "Package within the module; ./... in every module if omitted",
						Optional:    true,
						Suggest: func(ctx context.Context, p tree.Root, r *readline.Readline) []suggest.Suggest {
							return inst.completeTestPackages(ctx, r.Args().At(1))
						},
					},
					{
						Name:        "bench",
						Description: "Single benchmark to run; every benchmark in the package if omitted",
						Optional:    true,
						Suggest: func(ctx context.Context, p tree.Root, r *readline.Readline) []suggest.Suggest {
							return inst.completeBenchmarks(ctx, r.Args().At(1), r.Args().At(2))
						},
					},
				},
				Execute: inst.bench,
			},
			{
				Name:        "build",
				Description: "Run go build",
				Flags: func(ctx context.Context, r *readline.Readline, fs *readline.FlagSets) error {
					fs.Internal().Int("parallel", 0, "Number of parallel processes")
					fs.Internal().Bool("force", false, "Force rebuilding of up-to-date packages (go build -a)")
					fs.Internal().Bool("verbose", false, "Print the names of packages as they are compiled (go build -v)")
					fs.Internal().Bool("cgo", false, "Enable cgo (CGO_ENABLED=1)")

					return nil
				},
				Args: []*tree.Arg{
					pathModArg,
					{
						Name:        "package",
						Description: "Main package to build; every main package in the module if omitted",
						Repeat:      true,
						Optional:    true,
						Suggest: func(ctx context.Context, p tree.Root, r *readline.Readline) []suggest.Suggest {
							return inst.completePackages(ctx, r.Args().At(1))
						},
					},
				},
				Execute: inst.build,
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

// Description returns the command's one-line description.
func (c *Command) Description() string {
	return c.commandTree.Node().Description
}

// Complete returns shell autocompletion suggestions for the current input.
func (c *Command) Complete(ctx context.Context, r *readline.Readline) []suggest.Suggest {
	return c.commandTree.Complete(ctx, r)
}

// Execute runs the subcommand named in r's arguments.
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

// Skill implements the optional command.Skiller interface. The catalog renders
// `[path] [package] [target]` as three optional arguments and cannot show that
// they are read by index - so naming a package requires naming the module first
// - nor that omitting `[path]` widens every verb to every module in the
// checkout. It also cannot show that anything after `--` replaces the build
// tags instead of adding to them, or that implementing Lint(ctx, fix) enrols
// this provider in `arbitrary/lint`'s project-wide sweep.
func (c *Command) Skill(ctx context.Context, name string) string {
	return strings.ReplaceAll(skill, skillName, name)
}

// SkillMetadata implements the optional command.SkillMetadataer interface,
// supplying the frontmatter of this command's generated skill. The description
// names the everyday Go tasks rather than the toolchain, since this is the verb an
// agent reaches for constantly and the build-tag and multi-module traps apply to
// every one of them.
func (c *Command) SkillMetadata(ctx context.Context, name string) command.SkillMetadata {
	return command.SkillMetadata{
		Description: "Use when building, testing or maintaining this project's Go modules - " +
			"running tests, benchmarks or fuzzing, tidying or upgrading dependencies, running " +
			"golangci-lint, running go generate, managing the go.work workspace, or clearing " +
			"build and module caches. Also when a test compiles the wrong files because of build " +
			"tags, or a command ran against every module instead of one.",
	}
}

// Lint runs golangci-lint across every module (each directory containing a
// go.mod), passing --fix when fix is true. It implements arbitrary/lint's
// Linter interface, enrolling this command in the project-wide lint sweep.
func (c *Command) Lint(ctx context.Context, fix bool) error {
	c.l.Info("Running golangci-lint run...")

	args := []string{"run"}
	if fix {
		args = append(args, "--fix")
	}

	for _, value := range c.paths(ctx, "go.mod", true) {
		c.l.Info("└ " + value)

		if err := c.execGolangciLint(ctx, args...).Dir(value).Run(); err != nil {
			return err
		}
	}

	return nil
}

// ------------------------------------------------------------------------------------------------
// ~ Private methods
// ------------------------------------------------------------------------------------------------

func (c *Command) build(ctx context.Context, r *readline.Readline) error {
	var paths []string
	if r.Args().HasIndex(1) {
		paths = []string{r.Args().At(1)}
	} else {
		paths = c.paths(ctx, "go.mod", true)
	}

	slices.Sort(paths)

	args := c.getBuildTags()
	if r.AdditionalArgs().Len() > 1 {
		args = r.AdditionalArgs().From(1)
	}

	if value, _ := r.FlagSets().Internal().GetBool("force"); value {
		args = append(args, "-a")
	}

	if value, _ := r.FlagSets().Internal().GetBool("verbose"); value {
		args = append(args, "-v")
	}

	var envs []string
	if value, _ := r.FlagSets().Internal().GetBool("cgo"); value {
		envs = append(envs, "CGO_ENABLED=1")
	} else {
		envs = append(envs, "CGO_ENABLED=0")
	}

	// build only the selected packages, or every main package of each module
	type job struct{ dir, pkg string }

	var jobs []job

	if r.Args().HasIndex(2) {
		for _, pkg := range r.Args().From(2) {
			jobs = append(jobs, job{dir: r.Args().At(1), pkg: pkg})
		}
	} else {
		for _, dir := range paths {
			for _, pkg := range c.packages(ctx, dir) {
				jobs = append(jobs, job{dir: dir, pkg: pkg})
			}
		}
	}

	if len(jobs) == 0 {
		c.l.Info("No main packages found")
		return nil
	}

	c.l.Infof("Building %d executables ...", len(jobs))

	pkgs := make([]string, len(jobs))
	for i, j := range jobs {
		pkgs[i] = j.pkg
	}

	prefix := commonPathPrefix(pkgs)

	uiJobs := make([]ui.Job, 0, len(jobs))
	for _, j := range jobs {
		uiJobs = append(uiJobs, ui.Job{Name: strings.TrimPrefix(j.pkg, prefix), Run: func(ctx context.Context, t *ui.Task, w io.Writer) error {
			tmp, err := os.MkdirTemp("", "posh-go-build-*")
			if err != nil {
				return err
			}
			defer os.RemoveAll(tmp)

			out := filepath.Join(tmp, "bin")

			if err := shell.New(ctx, c.l, "go", "build", "-buildvcs=false", "-o", out).
				Args(args...).
				Args(j.pkg).
				Env(envs...).
				Dir(j.dir).
				Stdin(nil).
				Stdout(w).
				Stderr(w).
				Run(); err != nil {
				return err
			}

			info, err := os.Stat(out)
			if err != nil {
				return err
			}

			t.Size(formatSize(info.Size()))

			return nil
		}})
	}

	return ui.Run(ctx, c.l, c.parallel(r), uiJobs...)
}

// commonPathPrefix returns the longest prefix ending in "/" shared by all
// values, or "" for fewer than two values.
func commonPathPrefix(values []string) string {
	if len(values) < 2 {
		return ""
	}

	prefix := values[0]
	for _, v := range values[1:] {
		for !strings.HasPrefix(v, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}

	return prefix[:strings.LastIndex(prefix, "/")+1]
}

// formatSize renders a byte count with a binary unit, e.g. 12.3 MiB.
func formatSize(v int64) string {
	const unit = 1024
	if v < unit {
		return fmt.Sprintf("%d B", v)
	}

	div, exp := int64(unit), 0
	for n := v / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}

	return fmt.Sprintf("%.1f %ciB", float64(v)/float64(div), "KMGTPE"[exp])
}

func (c *Command) test(ctx context.Context, r *readline.Readline) error {
	return c.goTest(ctx, r, "test", testFormat(), func(name string) []string {
		if name != "" {
			return []string{"-run", "^" + name + "$"}
		}

		return nil
	}, nil)
}

func (c *Command) fuzz(ctx context.Context, r *readline.Readline) error {
	// without a target the corpus is run as regular tests; -fuzz can only target one
	corpus := []string{"-run", "^Fuzz"}

	return c.goTest(ctx, r, "test fuzz", "standard-verbose", func(name string) []string {
		if name != "" {
			return []string{"-fuzz", "^" + name + "$"}
		}

		return corpus
	}, corpus)
}

func (c *Command) bench(ctx context.Context, r *readline.Readline) error {
	return c.goTest(ctx, r, "test bench", "standard-verbose", func(name string) []string {
		pattern := "."
		if name != "" {
			pattern = "^" + name + "$"
		}

		return []string{"-bench", pattern, "-run", "^$"}
	}, []string{"-bench", ".", "-run", "^$"})
}

// goTestFlags registers the flags shared by test, fuzz and bench. Default flags are forwarded to
// go test; internal flags configure this provider and gotestsum.
func goTestFlags(fs *readline.FlagSets) error {
	fs.Internal().String("tags", "", "Comma separeted string of tags")
	fs.Internal().Int("parallel", 0, "Number of parallel processes")
	fs.Internal().String("format", "", "gotestsum output format; detected from the environment if empty")

	fs.Default().Int("count", 0, "Run each test and benchmark n times; 1 bypasses the test cache")
	fs.Default().Bool("race", false, "Enable data race detection")
	fs.Default().Duration("timeout", 0, "Panic if a test binary runs longer than this")

	if err := fs.Default().SetValues("count", "1"); err != nil {
		return err
	}

	return fs.Internal().SetValues("format",
		"pkgname-and-test-fails", "pkgname", "testname", "testdox", "dots", "dots-v2",
		"github-actions", "standard-quiet", "standard-verbose",
	)
}

// testFormat picks the gotestsum output format: GOTESTSUM_FORMAT wins, then github-actions on
// GitHub Actions, standard-verbose on any other CI and pkgname-and-test-fails locally.
func testFormat() string {
	switch {
	case os.Getenv("GOTESTSUM_FORMAT") != "":
		return os.Getenv("GOTESTSUM_FORMAT")
	case os.Getenv("GITHUB_ACTIONS") == "true":
		return "github-actions"
	case os.Getenv("CI") != "":
		return "standard-verbose"
	default:
		return "pkgname-and-test-fails"
	}
}

// goTest runs `go test` through gotestsum for the test/fuzz/bench commands. They share the same
// MODULE/PACKAGE/TARGET arguments, logging and parallelism; only the format and extra flags differ:
// selected(targetName) yields the flags for a chosen package (optionally a single target) and all
// yields the flags for the per-module `./...` fallback. fuzz and bench pin standard-verbose because
// the other formats hide fuzz progress and benchmark results.
func (c *Command) goTest(ctx context.Context, r *readline.Readline, label, format string, selected func(name string) []string, all []string) error {
	var (
		envs  []string
		paths []string
	)

	if r.Args().HasIndex(1) {
		paths = []string{r.Args().At(1)}
	} else {
		paths = c.paths(ctx, "go.mod", true)
	}

	slices.Sort(paths)

	fsi := r.FlagSets().Internal()
	if value, _ := fsi.GetString("tags"); value != "" {
		envs = append(envs, "GO_TEST_TAGS="+value)
	}

	if value, _ := fsi.GetString("format"); value != "" {
		format = value
	}

	// build tags, then the forwarded flags, then anything after `--`
	args := append(c.getBuildTags(), r.FlagSets().Default().Visited().Args()...)
	if r.AdditionalArgs().Len() > 1 {
		args = append(args, r.AdditionalArgs().From(1)...)
	}

	c.l.Infof("Running go %s ...", label)

	// run for the selected package, optionally a single target
	if pkg := r.Args().At(2); pkg != "" {
		runArgs := append(slices.Clone(args), selected(r.Args().At(3))...)

		c.l.Infof("🧪 | %s", pkg)

		start := time.Now()
		if err := shell.New(ctx, c.l, "gotestsum", "--format-hide-empty-pkg", "--hide-summary", "output", "--format", format, "--").
			Args(runArgs...).
			Args(pkg).
			Env(envs...).
			Dir(r.Args().At(1)).
			Run(); err != nil {
			c.l.Errorf("🧪 | %s ⏱︎ %s", pkg, time.Since(start).Truncate(time.Second).String())
			return err
		}

		c.l.Successf("🧪 | %s ⏱︎ %s", pkg, time.Since(start).Truncate(time.Second).String())

		return nil
	}

	runArgs := append(slices.Clone(args), all...)

	// not a ui job: the test output streams live
	wg, ctx := errgroup.WithContext(ctx)
	wg.SetLimit(max(c.parallel(r), 1))

	for i, value := range paths {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		wg.Go(func() error {
			c.l.Infof("🧪 | [%d|%d] %s", i+1, len(paths), value)

			start := time.Now()
			if err := shell.New(ctx, c.l, "gotestsum", "--format-hide-empty-pkg", "--hide-summary", "output", "--format", format, "--").
				Args(runArgs...).
				Args("./...").
				Env(envs...).
				Dir(value).
				Run(); err != nil {
				c.l.Errorf("🧪 | [%d|%d] %s ⏱︎ %s", i+1, len(paths), value, time.Since(start).Truncate(time.Second).String())
				return err
			}

			c.l.Successf("🧪 | [%d|%d] %s ⏱︎ %s", i+1, len(paths), value, time.Since(start).Truncate(time.Second).String())

			return nil
		})
	}

	return wg.Wait()
}

func (c *Command) modTidy(ctx context.Context, r *readline.Readline) error {
	var paths []string
	if r.Args().HasIndex(2) {
		paths = []string{r.Args().At(2)}
	} else {
		paths = c.paths(ctx, "go.mod", true)
	}

	slices.Sort(paths)

	var args []string
	if r.AdditionalArgs().Len() > 1 {
		args = r.AdditionalArgs().From(1)
	}

	c.l.Info("Running go mod tidy...")

	return c.runPaths(ctx, r, paths, func(ctx context.Context, dir string) *shell.Shell {
		return shell.New(ctx, c.l, "go", "mod", "tidy").
			Args(args...).
			Dir(dir)
	})
}

func (c *Command) modDownload(ctx context.Context, r *readline.Readline) error {
	var paths []string
	if r.Args().HasIndex(2) {
		paths = []string{r.Args().At(2)}
	} else {
		paths = c.paths(ctx, "go.mod", true)
	}

	slices.Sort(paths)

	var args []string
	if r.AdditionalArgs().Len() > 1 {
		args = r.AdditionalArgs().From(1)
	}

	c.l.Info("Running go mod download...")

	return c.runPaths(ctx, r, paths, func(ctx context.Context, dir string) *shell.Shell {
		return shell.New(ctx, c.l, "go", "mod", "download").
			Args(args...).
			Dir(dir)
	})
}

func (c *Command) modOutdated(ctx context.Context, r *readline.Readline) error {
	var paths []string
	if r.Args().HasIndex(2) {
		paths = []string{r.Args().At(2)}
	} else {
		paths = c.paths(ctx, "go.mod", true)
	}

	slices.Sort(paths)

	c.l.Info("Running go-mod-upgrade --list", strings.Join(c.modUpgradeArgs(r), " "))

	// not a ui job: go-mod-upgrade prompts even with --list
	wg, ctx := errgroup.WithContext(ctx)
	wg.SetLimit(max(c.parallel(r), 1))

	for _, value := range paths {
		wg.Go(func() error {
			c.l.Info("└ " + value)

			return shell.New(ctx, c.l, "go-mod-upgrade", "--list").
				Args(c.modUpgradeArgs(r)...).
				Dir(value).
				Run()
		})
	}

	return wg.Wait()
}

func (c *Command) modUpgrade(ctx context.Context, r *readline.Readline) error {
	var paths []string
	if r.Args().HasIndex(2) {
		paths = []string{r.Args().At(2)}
	} else {
		paths = c.paths(ctx, "go.mod", true)
	}

	slices.Sort(paths)

	// not a ui job: go-mod-upgrade is interactive and needs the terminal
	wg, ctx := errgroup.WithContext(ctx)
	wg.SetLimit(max(c.parallel(r), 1))
	c.l.Info("Running go-mod-upgrade", strings.Join(c.modUpgradeArgs(r), " "))

	for _, value := range paths {
		wg.Go(func() error {
			c.l.Info("└ " + value)

			// GOWORK=off: in workspace mode go-mod-upgrade walks every go.work
			// member itself, so the first run would cover all paths.
			return shell.New(ctx, c.l, "go-mod-upgrade").
				Args(c.modUpgradeArgs(r)...).
				Env("GOWORK=off").
				Dir(value).
				Run()
		})
	}

	return wg.Wait()
}

// modUpgradeArgs maps the shared flags to go-mod-upgrade arguments.
func (c *Command) modUpgradeArgs(r *readline.Readline) []string {
	fsi := r.FlagSets().Internal()
	args := []string{}

	if value, _ := fsi.GetString("cooldown"); value != "" {
		args = append(args, "--cooldown", value)
	}

	if value, _ := fsi.GetString("ignore"); value != "" {
		args = append(args, "--ignore", value)
	}

	for _, name := range []string{"no-major", "verbose", "force"} {
		if value, _ := fsi.GetBool(name); value {
			args = append(args, "--"+name)
		}
	}

	return args
}

func (c *Command) workInit(ctx context.Context, r *readline.Readline) error {
	if err := shell.New(ctx, c.l, "go", "work", "init").Run(); err != nil {
		return err
	}

	if err := shell.New(ctx, c.l, "go", "work", "use", "-r", ".").Run(); err != nil {
		return err
	}

	if err := shell.New(ctx, c.l, "go", "work", "sync").Run(); err != nil {
		return err
	}

	return nil
}

func (c *Command) workUse(ctx context.Context, r *readline.Readline) error {
	return shell.New(ctx, c.l, "go").
		Args(r.Args()...).
		Args(r.AdditionalArgs()...).
		Run()
}

func (c *Command) workSync(ctx context.Context, r *readline.Readline) error {
	if err := shell.New(ctx, c.l, "go", "work", "use", "-r", ".").Run(); err != nil {
		return err
	}

	if err := shell.New(ctx, c.l, "go", "work", "sync").Run(); err != nil {
		return err
	}

	return nil
}

func (c *Command) lint(ctx context.Context, r *readline.Readline) error {
	fs := r.FlagSets().Default()
	fsi := r.FlagSets().Internal()

	var paths []string
	if r.Args().HasIndex(1) {
		paths = []string{r.Args().At(1)}
	} else {
		paths = c.paths(ctx, "go.mod", true)
	}

	slices.Sort(paths)

	var args []string

	c.l.Info("Running golangci-lint run...")

	if value, _ := fsi.GetInt("parallel"); value != 0 {
		args = append(args, "--allow-parallel-runners")
	}

	jobs := make([]ui.Job, 0, len(paths))
	for _, dir := range paths {
		jobs = append(jobs, ui.Job{Name: dir, Run: func(ctx context.Context, t *ui.Task, w io.Writer) error {
			return c.execGolangciLint(ctx, "run").
				Args(args...).
				Args(fs.Visited().Args()...).
				Args(r.AdditionalArgs()...).
				Dir(dir).
				Stdin(nil).
				Stdout(w).
				Stderr(w).
				Run()
		}})
	}

	return ui.Run(ctx, c.l, c.parallel(r), jobs...)
}

func (c *Command) cleanBuildCache(ctx context.Context, r *readline.Readline) error {
	return shell.New(ctx, c.l, "go", "clean", "-cache").Run()
}

func (c *Command) cleanTestCache(ctx context.Context, r *readline.Readline) error {
	return shell.New(ctx, c.l, "go", "clean", "-testcache").Run()
}

func (c *Command) cleanModCache(ctx context.Context, r *readline.Readline) error {
	return shell.New(ctx, c.l, "go", "clean", "-modcache").Run()
}

func (c *Command) cleanFuzzCache(ctx context.Context, r *readline.Readline) error {
	return shell.New(ctx, c.l, "go", "clean", "-fuzzcache").Run()
}

func (c *Command) cleanLintCache(ctx context.Context, r *readline.Readline) error {
	return c.execGolangciLint(ctx, "cache", "clean").Run()
}

func (c *Command) generate(ctx context.Context, r *readline.Readline) error {
	var paths []string
	if r.Args().HasIndex(1) {
		paths = append(paths, r.Args().At(1))
	} else {
		paths = c.paths(ctx, "generate.go", false)
	}

	slices.Sort(paths)

	// not a ui job: generators may print or prompt
	wg, ctx := errgroup.WithContext(ctx)
	wg.SetLimit(max(c.parallel(r), 1))
	c.l.Info("Running go generate...")

	for _, value := range paths {
		wg.Go(func() error {
			c.l.Info("└ " + value)

			return shell.New(ctx, c.l,
				"go", "generate", value,
			).
				Args(r.AdditionalArgs()...).
				Run()
		})
	}

	return wg.Wait()
}

func (c *Command) completePaths(ctx context.Context, filename string, dir bool) []suggest.Suggest {
	return suggests.List(c.paths(ctx, filename, dir))
}

func (c *Command) completePackages(ctx context.Context, dir string) []suggest.Suggest {
	return suggests.List(c.packages(ctx, dir))
}

//nolint:forcetypeassert
func (c *Command) packages(ctx context.Context, dir string) []string {
	if dir == "" {
		dir = "."
	}

	return c.cache.Get("packages-"+strings.ReplaceAll(dir, "/", "-"), func() any {
		// only buildable targets, i.e. main packages
		dirs := c.goDirs(ctx, dir)
		if len(dirs) == 0 {
			return []string{}
		}

		out, err := shell.New(ctx, c.l, "go", "list", "-e", "-find", "-f", `'{{if eq .Name "main"}}{{.ImportPath}}{{end}}'`).
			Args(c.getBuildTags()...).
			Args(dirs...).
			Quiet().
			Dir(dir).
			Output()
		if err != nil {
			c.l.Info("failed to list packages", err.Error())
			return []string{}
		}

		ret := make([]string, 0)

		for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
			if line != "" {
				ret = append(ret, line)
			}
		}

		slices.Sort(ret)

		return slices.Compact(ret)
	}).([]string)
}

// goDirs returns the directories below dir that contain Go files, relative to dir and skipping
// anything git ignores: go list itself has no ignore support.
func (c *Command) goDirs(ctx context.Context, dir string) []string {
	values, err := git.Find(ctx, dir, "*.go")
	if err != nil {
		c.l.Debug("failed to list go files", err.Error())
		return nil
	}

	ret := make([]string, 0, len(values))

	for _, value := range values {
		if rel, err := filepath.Rel(dir, value); err == nil {
			ret = append(ret, "./"+path.Dir(filepath.ToSlash(rel)))
		}
	}

	slices.Sort(ret)

	return slices.Compact(ret)
}

func (c *Command) completeTestPackages(ctx context.Context, dir string) []suggest.Suggest {
	return suggests.List(c.testPackages(ctx, dir))
}

//nolint:forcetypeassert
func (c *Command) testPackages(ctx context.Context, dir string) []string {
	if dir == "" {
		dir = "."
	}

	return c.cache.Get("test-packages-"+strings.ReplaceAll(dir, "/", "-"), func() any {
		// only packages that contain tests, rendered relative to their module
		dirs := c.goDirs(ctx, dir)
		if len(dirs) == 0 {
			return []string{}
		}

		out, err := shell.New(ctx, c.l, "go", "list", "-e", "-f", `'{{if and .Module (or .TestGoFiles .XTestGoFiles)}}{{.Module.Path}} {{.ImportPath}}{{end}}'`).
			Args(c.getBuildTags()...).
			Args(dirs...).
			Quiet().
			Dir(dir).
			Output()
		if err != nil {
			c.l.Debug("failed to list test packages", err.Error())
			return []string{}
		}

		ret := make([]string, 0)

		for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
			module, importPath, ok := strings.Cut(line, " ")
			if !ok {
				continue
			}

			switch {
			case importPath == module:
				ret = append(ret, ".")
			case strings.HasPrefix(importPath, module+"/"):
				ret = append(ret, "./"+strings.TrimPrefix(importPath, module+"/"))
			default:
				ret = append(ret, importPath)
			}
		}

		slices.Sort(ret)

		return slices.Compact(ret)
	}).([]string)
}

func (c *Command) completeTests(ctx context.Context, dir, pkg string) []suggest.Suggest {
	if pkg == "" {
		return nil
	}

	return suggests.List(c.list(ctx, dir, pkg, "Test"))
}

func (c *Command) completeFuzz(ctx context.Context, dir, pkg string) []suggest.Suggest {
	if pkg == "" {
		return nil
	}

	return suggests.List(c.list(ctx, dir, pkg, "Fuzz"))
}

func (c *Command) completeBenchmarks(ctx context.Context, dir, pkg string) []suggest.Suggest {
	if pkg == "" {
		return nil
	}

	return suggests.List(c.list(ctx, dir, pkg, "Benchmark"))
}

// list returns the names of a single package's tests/fuzz/benchmarks whose name starts with the
// given prefix (e.g. "Test", "Fuzz", "Benchmark"). Only that package is compiled, so it is fast.
//
//nolint:forcetypeassert
func (c *Command) list(ctx context.Context, dir, pkg, prefix string) []string {
	if dir == "" {
		dir = "."
	}

	return c.cache.Get("list-"+prefix+"-"+strings.ReplaceAll(dir+"-"+pkg, "/", "-"), func() any {
		out, err := shell.New(ctx, c.l, "go", "test", "-list", "^"+prefix).
			Args(c.getBuildTags()...).
			Args(pkg).
			Quiet().
			Dir(dir).
			Output()
		if err != nil {
			c.l.Debug("failed to list tests", err.Error())
			return []string{}
		}

		ret := make([]string, 0)

		for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
			// -list also prints a trailing "ok <pkg> <time>" summary; keep only matching names
			if strings.HasPrefix(line, prefix) {
				ret = append(ret, line)
			}
		}

		slices.Sort(ret)

		return slices.Compact(ret)
	}).([]string)
}

//nolint:forcetypeassert
func (c *Command) paths(ctx context.Context, filename string, dir bool) []string {
	return c.cache.Get("paths-"+filename, func() any {
		if value, err := git.Find(ctx, ".", filename); err != nil {
			c.l.Debug("failed to walk files", err.Error())
			return []string{}
		} else if dir {
			for i, s := range value {
				value[i] = path.Dir(s)
			}

			return value
		} else {
			return value
		}
	}).([]string)
}

// parallel returns the --parallel flag value, the number of parallel jobs.
func (c *Command) parallel(r *readline.Readline) int {
	value, _ := r.FlagSets().Internal().GetInt("parallel")

	return value
}

// runPaths runs the shell returned by cmd for every path as a ui job.
func (c *Command) runPaths(ctx context.Context, r *readline.Readline, paths []string, cmd func(ctx context.Context, path string) *shell.Shell) error {
	jobs := make([]ui.Job, 0, len(paths))
	for _, path := range paths {
		jobs = append(jobs, ui.Job{Name: path, Run: func(ctx context.Context, t *ui.Task, w io.Writer) error {
			return cmd(ctx, path).Stdin(nil).Stdout(w).Stderr(w).Run()
		}})
	}

	return ui.Run(ctx, c.l, c.parallel(r), jobs...)
}

func (c *Command) getBuildTags() []string {
	var buildTags []string
	if value := env.GetString("GO_BUILD_TAGS", "safe"); value != "" {
		buildTags = append(buildTags, "-tags", value)
	}

	return buildTags
}
