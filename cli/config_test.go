package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rwmyers/orchard-cli/vcs"
)

// writeConfig puts a configuration file in dir and returns its path.
func writeConfig(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, configFileName)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

// configTree lays out a root tree and a plant directory under a temporary
// parent, the layout `orchard setup` suggests, and returns the parent. Nothing
// is a repository: these tests only follow paths.
func configTree(t *testing.T) (parent, rootTree, plantDir string) {
	t.Helper()
	parent = t.TempDir()
	rootTree = filepath.Join(parent, "root")
	plantDir = filepath.Join(parent, "plants")
	for _, dir := range []string{rootTree, plantDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
	}
	return parent, rootTree, plantDir
}

func TestFindConfig(t *testing.T) {
	t.Run("the directory itself comes first", func(t *testing.T) {
		parent, _, plantDir := configTree(t)
		writeConfig(t, parent, "root_tree = /code/repo\nplant_dir = /code\n")
		want := writeConfig(t, plantDir, "root_tree = /other\nplant_dir = /other\n")
		if got := findConfig(plantDir); got != want {
			t.Errorf("findConfig(%s) = %q, want %q", plantDir, got, want)
		}
	})

	t.Run("a parent is searched", func(t *testing.T) {
		parent, _, plantDir := configTree(t)
		want := writeConfig(t, parent, "root_tree = root\nplant_dir = plants\n")
		if got := findConfig(plantDir); got != want {
			t.Errorf("findConfig(%s) = %q, want %q", plantDir, got, want)
		}
	})

	t.Run("a distant ancestor is searched", func(t *testing.T) {
		parent, _, plantDir := configTree(t)
		want := writeConfig(t, parent, "root_tree = root\nplant_dir = plants\n")
		deep := filepath.Join(plantDir, "wt1", "internal", "cli")
		if err := os.MkdirAll(deep, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if got := findConfig(deep); got != want {
			t.Errorf("findConfig(%s) = %q, want %q", deep, got, want)
		}
	})

	t.Run("a directory of that name is not a configuration", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, configFileName), 0o755); err != nil {
			t.Fatalf("Mkdir: %v", err)
		}
		if got := findConfig(dir); got != "" {
			t.Errorf("findConfig(%s) = %q, want nothing", dir, got)
		}
	})

	t.Run("nothing anywhere above", func(t *testing.T) {
		dir := t.TempDir()
		if got := findConfig(dir); got != "" {
			t.Errorf("findConfig(%s) = %q, want nothing", dir, got)
		}
	})
}

func TestResolveConfig(t *testing.T) {
	t.Run("the working directory comes first", func(t *testing.T) {
		_ = isolate(t)
		_, rootTree, plantDir := configTree(t)
		writeConfig(t, plantDir, "root_tree = "+rootTree+"\nplant_dir = "+plantDir+"\n")
		t.Chdir(plantDir)

		cfg, err := resolveConfig("")
		if err != nil {
			t.Fatalf("resolveConfig() error = %v", err)
		}
		if cfg.RootTree != rootTree || cfg.PlantDir != plantDir {
			t.Errorf("resolveConfig() = %+v, want root_tree=%s plant_dir=%s", cfg, rootTree, plantDir)
		}
	})

	t.Run("an ancestor is searched", func(t *testing.T) {
		_ = isolate(t)
		parent, rootTree, plantDir := configTree(t)
		writeConfig(t, parent, "root_tree = "+rootTree+"\nplant_dir = "+plantDir+"\n")
		// The case this is all for: standing in the plant directory, where
		// there is no configuration, with one directly above it.
		t.Chdir(plantDir)

		cfg, err := resolveConfig("")
		if err != nil {
			t.Fatalf("resolveConfig() error = %v", err)
		}
		if cfg.RootTree != rootTree || cfg.PlantDir != plantDir {
			t.Errorf("resolveConfig() = %+v, want root_tree=%s plant_dir=%s", cfg, rootTree, plantDir)
		}
	})

	t.Run("relative paths resolve against the file, not the caller", func(t *testing.T) {
		_ = isolate(t)
		parent, rootTree, plantDir := configTree(t)
		writeConfig(t, parent, "root_tree = root\nplant_dir = plants\n")
		t.Chdir(plantDir)

		cfg, err := resolveConfig("")
		if err != nil {
			t.Fatalf("resolveConfig() error = %v", err)
		}
		if cfg.RootTree != rootTree || cfg.PlantDir != plantDir {
			t.Errorf("resolveConfig() = %+v, want root_tree=%s plant_dir=%s", cfg, rootTree, plantDir)
		}
	})

	t.Run("an explicit path skips the search", func(t *testing.T) {
		_ = isolate(t)
		_, rootTree, plantDir := configTree(t)
		explicit := filepath.Join(t.TempDir(), "custom.conf")
		if err := os.WriteFile(explicit,
			[]byte("root_tree = "+rootTree+"\nplant_dir = "+plantDir+"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		// A configuration the search would have found first, to prove it is
		// not the one used.
		writeConfig(t, plantDir, "root_tree = /gone\nplant_dir = /gone-too\n")
		t.Chdir(plantDir)

		cfg, err := resolveConfig(explicit)
		if err != nil {
			t.Fatalf("resolveConfig() error = %v", err)
		}
		if cfg.RootTree != rootTree {
			t.Errorf("resolveConfig() root_tree = %s, want %s", cfg.RootTree, rootTree)
		}
	})

	t.Run("the global path is the last resort", func(t *testing.T) {
		_ = isolate(t)
		_, rootTree, plantDir := configTree(t)
		if err := os.MkdirAll(filepath.Dir(globalConfigPath()), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(globalConfigPath(),
			[]byte("root_tree = "+rootTree+"\nplant_dir = "+plantDir+"\n"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		cfg, err := resolveConfig("")
		if err != nil {
			t.Fatalf("resolveConfig() error = %v", err)
		}
		if cfg.RootTree != rootTree || cfg.PlantDir != plantDir {
			t.Errorf("resolveConfig() = %+v, want root_tree=%s plant_dir=%s", cfg, rootTree, plantDir)
		}
	})

	t.Run("nothing found says where it looked", func(t *testing.T) {
		workDir := isolate(t)

		_, err := resolveConfig("")
		if err == nil {
			t.Fatalf("resolveConfig() error = nil, want a not-found error")
		}
		for _, want := range []string{"no " + configFileName + " found", workDir, "any directory above it", globalConfigPath()} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("resolveConfig() error = %q, want it to mention %q", err, want)
			}
		}
	})
}

// TestRunRemoveFromBelowTheConfigDirectory is the case config discovery is
// for: `orchard remove` run from inside the plant directory must remove what
// it would have removed from beside the configuration file.
func TestRunRemoveFromBelowTheConfigDirectory(t *testing.T) {
	_ = isolate(t)
	parent, rootTree, plantDir := configTree(t)
	writeConfig(t, parent, "root_tree = root\nplant_dir = plants\n")
	t.Chdir(plantDir)

	cfg, err := resolveConfig("")
	if err != nil {
		t.Fatalf("resolveConfig() error = %v", err)
	}
	driver := &plainDriver{worktrees: []vcs.Worktree{{Name: "wt1", Path: filepath.Join(plantDir, "wt1")}}}
	o := &orchard{Config: cfg, driver: driver, caps: vcs.CapabilitiesOf(driver)}

	if err := runRemove(o, []string{"wt1"}, false); err != nil {
		t.Fatalf("runRemove() error = %v", err)
	}
	want := []vcs.RemoveRequest{{Root: rootTree, Name: "wt1", Path: filepath.Join(plantDir, "wt1")}}
	if !reflect.DeepEqual(driver.removed, want) {
		t.Errorf("runRemove() asked for %+v, want %+v", driver.removed, want)
	}
}

func TestParseConfigPreRemove(t *testing.T) {
	t.Run("optional when omitted", func(t *testing.T) {
		dir := t.TempDir()
		path := writeConfig(t, dir, "root_tree = /repo\nplant_dir = /plants\n")
		cfg, err := parseConfig(path)
		if err != nil {
			t.Fatalf("parseConfig() error = %v", err)
		}
		if cfg.PreRemove != "" {
			t.Errorf("PreRemove = %q, want empty", cfg.PreRemove)
		}
	})

	t.Run("reads the configured shell command", func(t *testing.T) {
		dir := t.TempDir()
		want := "./scripts/pre-remove.sh --flag=1"
		path := writeConfig(t, dir, "root_tree = /repo\nplant_dir = /plants\npre_remove = "+want+"\n")
		cfg, err := parseConfig(path)
		if err != nil {
			t.Fatalf("parseConfig() error = %v", err)
		}
		if cfg.PreRemove != want {
			t.Errorf("PreRemove = %q, want %q", cfg.PreRemove, want)
		}
	})
}
