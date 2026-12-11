package task

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pkg/errors"
	"gopkg.in/yaml.v3"
)

// Config holds the inline task definitions and an optional directory of
// further task files.
type Config struct {
	// Path to the directory containing tasks
	Path string `json:"path" yaml:"path"`
	// Task configurations
	Tasks map[string]Task `json:"tasks" yaml:"tasks"`
}

// Names returns the names of every non-hidden task, from both Tasks and any
// .yaml files found under Path, sorted.
func (c Config) Names() []string {
	var ret []string

	tasks := map[string]Task{}
	for k, v := range c.Tasks {
		v.flatten(k, tasks)
	}

	for k, v := range tasks {
		if !v.Hidden {
			ret = append(ret, k)
		}
	}

	// Read YAML files from the path
	if c.Path != "" {
		if entries, err := os.ReadDir(c.Path); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					name := entry.Name()
					if before, ok := strings.CutSuffix(name, ".yaml"); ok {
						// Remove the extension
						nameWithoutExt := strings.TrimSuffix(before, ".yml")
						ret = append(ret, nameWithoutExt)
					}
				}
			}
		}
	}

	sort.Strings(ret)

	return ret
}

// AllTasks returns every task from Tasks merged with those loaded from
// .yaml files under Path, keyed by name, with nested tasks keyed
// "<parent> <child>"; a file task overrides a configured
// task of the same name. It returns an error if a task file cannot be read
// or parsed.
func (c Config) AllTasks() (map[string]Task, error) {
	// Copy rather than alias: the file tasks below are written into this map, and
	// aliasing c.Tasks would mutate the caller's config - silently replacing a
	// configured task with a same-named file task - and panic outright when
	// Tasks is nil but Path is set.
	ret := make(map[string]Task, len(c.Tasks))
	for k, v := range c.Tasks {
		v.flatten(k, ret)
	}

	if c.Path != "" {
		if entries, err := os.ReadDir(c.Path); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					name := entry.Name()
					if strings.HasSuffix(name, ".yaml") {
						data, err := os.ReadFile(filepath.Join(c.Path, name))
						if err != nil {
							return nil, errors.Wrap(err, "failed to read task file "+name)
						}

						var task Task
						if err := yaml.Unmarshal(data, &task); err != nil {
							return nil, errors.Wrap(err, "failed to unmarshal task file "+name)
						}

						task.flatten(strings.TrimSuffix(name, ".yaml"), ret)
					}
				}
			}
		}
	}

	return ret, nil
}
