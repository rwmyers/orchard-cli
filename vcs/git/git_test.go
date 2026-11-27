package git

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rwmyers/orchard-cli/vcs"
)

func TestParseWorktrees(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    []vcs.Worktree
		wantErr bool
	}{
		{
			name:  "empty input",
			input: "",
			want:  nil,
		},
		{
			name: "single worktree",
			input: `worktree /path/to/plant/wt1
HEAD c876b767ca3a361d934aec79846c000966825c80
branch refs/heads/wt1
`,
			want: []vcs.Worktree{
				{Name: "wt1", Path: "/path/to/plant/wt1"},
			},
		},
		{
			name: "multiple worktrees",
			input: `worktree /path/to/plant/wt1
HEAD c876b767ca3a361d934aec79846c000966825c80
branch refs/heads/wt1

worktree /path/to/plant/wt2
HEAD 123456
branch refs/heads/wt2
`,
			want: []vcs.Worktree{
				{Name: "wt1", Path: "/path/to/plant/wt1"},
				{Name: "wt2", Path: "/path/to/plant/wt2"},
			},
		},
		{
			name: "prunable worktree",
			input: `worktree /path/to/plant/wt2
HEAD c876b767ca3a361d934aec79846c000966825c80
branch refs/heads/wt2
prunable gitdir file points to non-existent location
`,
			want: []vcs.Worktree{
				{Name: "wt2", Path: "/path/to/plant/wt2"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseWorktrees([]byte(tt.input))
			if (err != nil) != tt.wantErr {
				t.Errorf("parseWorktrees() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseWorktrees() = %v, want %v", got, tt.want)
			}
		})
	}
}

// gitIn runs git in dir for a test's setup, failing the test if it does.
func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
}

// newRoot makes a repository with one commit on main, along with a bare
// repository it can be given as a remote.
func newRoot(t *testing.T) (root, upstream string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "t@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "t@example.com")

	vcs.SetOutput(io.Discard, io.Discard)
	t.Cleanup(func() { vcs.SetOutput(os.Stdout, os.Stderr) })

	dir := t.TempDir()
	root = filepath.Join(dir, "root")
	upstream = filepath.Join(dir, "upstream.git")
	gitIn(t, dir, "init", "--quiet", "--bare", upstream)
	gitIn(t, dir, "init", "--quiet", "--initial-branch", "main", root)
	gitIn(t, root, "commit", "--quiet", "--allow-empty", "--message", "first")
	return root, upstream
}

func TestUpdateRoot(t *testing.T) {
	t.Run("pulls from the upstream", func(t *testing.T) {
		root, upstream := newRoot(t)
		gitIn(t, root, "remote", "add", "origin", upstream)
		gitIn(t, root, "push", "--quiet", "--set-upstream", "origin", "main")

		// A second clone pushes a commit the root tree does not have yet.
		other := filepath.Join(t.TempDir(), "other")
		gitIn(t, root, "clone", "--quiet", "--branch", "main", upstream, other)
		gitIn(t, other, "commit", "--quiet", "--allow-empty", "--message", "second")
		gitIn(t, other, "push", "--quiet")

		if err := (Driver{}).UpdateRoot(root); err != nil {
			t.Fatalf("UpdateRoot() error = %v", err)
		}
		subject, err := vcs.Output(root, "git", "log", "-1", "--format=%s")
		if err != nil {
			t.Fatalf("git log: %v", err)
		}
		if got := strings.TrimSpace(string(subject)); got != "second" {
			t.Errorf("root HEAD is %q after UpdateRoot(), want the pulled commit %q", got, "second")
		}
	})

	// `git pull` fails with "There is no tracking information for the current
	// branch", which would fail every `orchard add` in such a repository.
	t.Run("skips a branch with no remotes", func(t *testing.T) {
		root, _ := newRoot(t)
		if err := (Driver{}).UpdateRoot(root); err != nil {
			t.Errorf("UpdateRoot() error = %v, want a branch with nothing to pull to be left alone", err)
		}
	})

	t.Run("skips a branch with no upstream", func(t *testing.T) {
		root, upstream := newRoot(t)
		gitIn(t, root, "remote", "add", "origin", upstream)
		gitIn(t, root, "push", "--quiet", "origin", "main")
		if err := (Driver{}).UpdateRoot(root); err != nil {
			t.Errorf("UpdateRoot() error = %v, want a branch with no upstream to be left alone", err)
		}
	})

	t.Run("skips a detached HEAD", func(t *testing.T) {
		root, _ := newRoot(t)
		gitIn(t, root, "checkout", "--quiet", "--detach")
		if err := (Driver{}).UpdateRoot(root); err != nil {
			t.Errorf("UpdateRoot() error = %v, want a detached HEAD to be left alone", err)
		}
	})

	// Having an upstream that cannot be reached is a real failure to bring
	// the root tree up to date, not a reason to skip.
	t.Run("fails when the upstream cannot be pulled", func(t *testing.T) {
		root, upstream := newRoot(t)
		gitIn(t, root, "remote", "add", "origin", upstream)
		gitIn(t, root, "push", "--quiet", "--set-upstream", "origin", "main")
		if err := os.RemoveAll(upstream); err != nil {
			t.Fatal(err)
		}
		if err := (Driver{}).UpdateRoot(root); err == nil {
			t.Error("UpdateRoot() error = nil, want the failed pull reported")
		}
	})
}

func TestNothingToPull(t *testing.T) {
	root, upstream := newRoot(t)
	reason, err := nothingToPull(root)
	if err != nil {
		t.Fatalf("nothingToPull() error = %v", err)
	}
	if want := "Branch main in " + root + " has no upstream"; reason != want {
		t.Errorf("nothingToPull() = %q, want %q", reason, want)
	}

	// Configured but never fetched, so @{upstream} would not resolve: the pull
	// is still worth attempting, and would fetch it.
	gitIn(t, root, "remote", "add", "origin", upstream)
	gitIn(t, root, "config", "branch.main.remote", "origin")
	gitIn(t, root, "config", "branch.main.merge", "refs/heads/main")
	if reason, err := nothingToPull(root); err != nil || reason != "" {
		t.Errorf("nothingToPull() = %q, %v, want an upstream to pull from", reason, err)
	}

	gitIn(t, root, "checkout", "--quiet", "--detach")
	reason, err = nothingToPull(root)
	if err != nil {
		t.Fatalf("nothingToPull() error = %v", err)
	}
	if want := "HEAD in " + root + " is detached"; reason != want {
		t.Errorf("nothingToPull() = %q, want %q", reason, want)
	}
}
