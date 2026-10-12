package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rwmyers/orchard-cli/vcs"
)

// plainDriver stands for a system with none of orchard's optional model — no
// branches tied to worktrees, no remote, no base to start from. jj is close to
// this. It records what orchard asked of it so the tests can check orchard
// asked for nothing more.
type plainDriver struct {
	worktrees []vcs.Worktree
	added     []vcs.AddRequest
	removed   []vcs.RemoveRequest
}

func (*plainDriver) Name() string { return "plain" }

func (*plainDriver) Detect(dir string) (string, error) { return dir, nil }

func (d *plainDriver) ListWorktrees(string) ([]vcs.Worktree, error) { return d.worktrees, nil }

func (d *plainDriver) AddWorktree(req vcs.AddRequest) error {
	d.added = append(d.added, req)
	d.worktrees = append(d.worktrees, vcs.Worktree{Name: req.Name, Path: req.Path})
	return nil
}

func (d *plainDriver) RemoveWorktree(req vcs.RemoveRequest) error {
	d.removed = append(d.removed, req)
	return nil
}

// branchingDriver adds git's branch-per-worktree model on top.
type branchingDriver struct {
	plainDriver
	branches map[string]bool
	deleted  []string
}

func newBranchingDriver() *branchingDriver {
	return &branchingDriver{branches: map[string]bool{}}
}

func (*branchingDriver) Name() string { return "branching" }

func (d *branchingDriver) BranchExists(_, name string) (bool, error) { return d.branches[name], nil }

func (d *branchingDriver) DeleteBranch(_, name string) error {
	d.deleted = append(d.deleted, name)
	delete(d.branches, name)
	return nil
}

func (d *branchingDriver) AddWorktree(req vcs.AddRequest) error {
	d.branches[req.Name] = true
	return d.plainDriver.AddWorktree(req)
}

// basingDriver can start a worktree from a given ref, the way a driver backing
// `--base` must.
type basingDriver struct {
	branchingDriver
}

func newBasingDriver() *basingDriver {
	return &basingDriver{branchingDriver: *newBranchingDriver()}
}

func (*basingDriver) Name() string { return "basing" }

func (*basingDriver) BaseExists(_, base string) (bool, error) { return base == "main", nil }

// testOrchard wires a driver up to a configuration pointing at paths that are
// never touched, since none of these drivers goes near the filesystem.
func testOrchard(driver vcs.Driver) *orchard {
	return &orchard{
		Config: &Config{RootTree: "/repo", PlantDir: "/plants", VCS: driver.Name()},
		driver: driver,
		caps:   vcs.CapabilitiesOf(driver),
	}
}

func TestRunAddRejectsBaseADriverCannotHonour(t *testing.T) {
	// Silently ignoring --base would plant the batch on the wrong commit
	// without saying so, which is worse than refusing.
	driver := &plainDriver{}
	err := runAdd(testOrchard(driver), []string{"wt1"}, "main")
	if err == nil || !strings.Contains(err.Error(), "--base") {
		t.Fatalf("runAdd() error = %v, want it to refuse --base", err)
	}
	if len(driver.added) != 0 {
		t.Errorf("runAdd() created %d worktree(s) after refusing the base", len(driver.added))
	}
}

func TestRunAddSkipsBranchChecksWithoutABrancher(t *testing.T) {
	driver := &plainDriver{}
	if err := runAdd(testOrchard(driver), []string{"wt1", "wt2"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	want := []vcs.AddRequest{
		{Root: "/repo", Name: "wt1", Path: filepath.Join("/plants", "wt1")},
		{Root: "/repo", Name: "wt2", Path: filepath.Join("/plants", "wt2")},
	}
	if !reflect.DeepEqual(driver.added, want) {
		t.Errorf("runAdd() asked for %+v, want %+v", driver.added, want)
	}
}

func TestRunAddRefusesATakenBranch(t *testing.T) {
	driver := newBranchingDriver()
	driver.branches["wt1"] = true

	err := runAdd(testOrchard(driver), []string{"wt1"}, "")
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("runAdd() error = %v, want it to refuse the taken branch", err)
	}
	if len(driver.added) != 0 {
		t.Errorf("runAdd() created a worktree despite the taken branch")
	}
}

func TestRunRemoveWithoutABrancher(t *testing.T) {
	driver := &plainDriver{}
	if err := runAdd(testOrchard(driver), []string{"wt1"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	// Removal must not insist on a branch that this system never had.
	if err := runRemove(testOrchard(driver), []string{"wt1"}, false); err != nil {
		t.Fatalf("runRemove() error = %v", err)
	}
	want := []vcs.RemoveRequest{{Root: "/repo", Name: "wt1", Path: filepath.Join("/plants", "wt1")}}
	if !reflect.DeepEqual(driver.removed, want) {
		t.Errorf("runRemove() asked for %+v, want %+v", driver.removed, want)
	}
}

func TestRunRemoveDeletesTheBranchWithABrancher(t *testing.T) {
	driver := newBranchingDriver()
	if err := runAdd(testOrchard(driver), []string{"wt1"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}
	if err := runRemove(testOrchard(driver), []string{"wt1"}, false); err != nil {
		t.Fatalf("runRemove() error = %v", err)
	}
	if want := []string{"wt1"}; !reflect.DeepEqual(driver.deleted, want) {
		t.Errorf("runRemove() deleted %v, want %v", driver.deleted, want)
	}
}

func TestRunUpdateReplantsAnExistingWorktree(t *testing.T) {
	driver := newBranchingDriver()
	if err := runAdd(testOrchard(driver), []string{"wt1"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	if err := runUpdate(testOrchard(driver), []string{"wt1"}, "", false); err != nil {
		t.Fatalf("runUpdate() error = %v", err)
	}

	wantRemoved := []vcs.RemoveRequest{{Root: "/repo", Name: "wt1", Path: filepath.Join("/plants", "wt1")}}
	if !reflect.DeepEqual(driver.removed, wantRemoved) {
		t.Errorf("runUpdate() removed %+v, want %+v", driver.removed, wantRemoved)
	}
	if want := []string{"wt1"}; !reflect.DeepEqual(driver.deleted, want) {
		t.Errorf("runUpdate() deleted branches %v, want %v", driver.deleted, want)
	}
	// Planted once by the setup add and once by the update.
	wantAdded := []vcs.AddRequest{
		{Root: "/repo", Name: "wt1", Path: filepath.Join("/plants", "wt1")},
		{Root: "/repo", Name: "wt1", Path: filepath.Join("/plants", "wt1")},
	}
	if !reflect.DeepEqual(driver.added, wantAdded) {
		t.Errorf("runUpdate() asked for %+v, want %+v", driver.added, wantAdded)
	}
}

func TestRunUpdateAddsAWorktreeThatIsNotPlanted(t *testing.T) {
	// Nothing to remove is not an error: update on a fresh name is just add.
	driver := newBranchingDriver()
	if err := runUpdate(testOrchard(driver), []string{"wt1"}, "", false); err != nil {
		t.Fatalf("runUpdate() error = %v", err)
	}
	if len(driver.removed) != 0 {
		t.Errorf("runUpdate() removed %d worktree(s), want none", len(driver.removed))
	}
	want := []vcs.AddRequest{{Root: "/repo", Name: "wt1", Path: filepath.Join("/plants", "wt1")}}
	if !reflect.DeepEqual(driver.added, want) {
		t.Errorf("runUpdate() asked for %+v, want %+v", driver.added, want)
	}
}

func TestRunUpdateReplantsOnlyWhatIsPlanted(t *testing.T) {
	driver := newBranchingDriver()
	if err := runAdd(testOrchard(driver), []string{"old"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	if err := runUpdate(testOrchard(driver), []string{"old", "new"}, "", false); err != nil {
		t.Fatalf("runUpdate() error = %v", err)
	}

	// Only the planted name is removed, and both are planted afterwards.
	if len(driver.removed) != 1 || driver.removed[0].Name != "old" {
		t.Errorf("runUpdate() removed %+v, want only \"old\"", driver.removed)
	}
	var replanted []string
	for _, req := range driver.added[1:] {
		replanted = append(replanted, req.Name)
	}
	if want := []string{"old", "new"}; !reflect.DeepEqual(replanted, want) {
		t.Errorf("runUpdate() planted %v, want %v", replanted, want)
	}
}

func TestRunUpdatePassesTheBaseThrough(t *testing.T) {
	driver := newBasingDriver()
	if err := runAdd(testOrchard(driver), []string{"wt1"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}
	if err := runUpdate(testOrchard(driver), []string{"wt1"}, "main", false); err != nil {
		t.Fatalf("runUpdate() error = %v", err)
	}
	if got := driver.added[len(driver.added)-1].Base; got != "main" {
		t.Errorf("runUpdate() replanted from base %q, want %q", got, "main")
	}
}

func TestRunUpdateRefusesABaseADriverCannotHonourBeforeRemoving(t *testing.T) {
	// Refusing after the removal would have thrown the worktree away for an
	// update that was never going to happen.
	driver := &plainDriver{}
	if err := runAdd(testOrchard(driver), []string{"wt1"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	err := runUpdate(testOrchard(driver), []string{"wt1"}, "main", false)
	if err == nil || !strings.Contains(err.Error(), "--base") {
		t.Fatalf("runUpdate() error = %v, want it to refuse --base", err)
	}
	if len(driver.removed) != 0 {
		t.Errorf("runUpdate() removed a worktree before refusing the base")
	}
}

func TestRunUpdateRefusesAnUnresolvableBaseBeforeRemoving(t *testing.T) {
	// The driver takes --base but cannot resolve this one. Finding that out
	// after the removal would have destroyed the worktree for an update that
	// was never going to happen.
	driver := newBasingDriver()
	if err := runAdd(testOrchard(driver), []string{"wt1"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}
	planted := len(driver.added)

	err := runUpdate(testOrchard(driver), []string{"wt1"}, "nosuchref", false)
	if err == nil || !strings.Contains(err.Error(), "nosuchref") {
		t.Fatalf("runUpdate() error = %v, want it to refuse the unresolvable base", err)
	}
	if len(driver.removed) != 0 {
		t.Errorf("runUpdate() removed a worktree before refusing the base")
	}
	if len(driver.deleted) != 0 {
		t.Errorf("runUpdate() deleted a branch before refusing the base")
	}
	if len(driver.added) != planted {
		t.Errorf("runUpdate() planted %d worktree(s) after refusing the base", len(driver.added)-planted)
	}
}

func TestRunUpdateRefusesADuplicateNameBeforeRemoving(t *testing.T) {
	driver := newBranchingDriver()
	if err := runAdd(testOrchard(driver), []string{"wt1"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	err := runUpdate(testOrchard(driver), []string{"wt1", "wt1"}, "", false)
	if err == nil || !strings.Contains(err.Error(), "named more than once") {
		t.Fatalf("runUpdate() error = %v, want it to refuse the duplicate", err)
	}
	if len(driver.removed) != 0 {
		t.Errorf("runUpdate() removed a worktree before refusing the duplicate")
	}
}

func TestRunUpdateStopsWhenAdditionWouldFail(t *testing.T) {
	// A branch left behind without its worktree is add's problem, and update
	// stops on it the same way rather than planting over it.
	driver := newBranchingDriver()
	driver.branches["wt1"] = true

	err := runUpdate(testOrchard(driver), []string{"wt1"}, "", false)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("runUpdate() error = %v, want it to refuse the taken branch", err)
	}
	if len(driver.added) != 0 {
		t.Errorf("runUpdate() planted a worktree despite the taken branch")
	}
}

func TestRunUpdateCheckRefusesWorktreesHoldingWork(t *testing.T) {
	driver := newInspectingDriver()
	if err := runAdd(testOrchard(driver), []string{"clean", "dirty"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}
	driver.state["dirty"] = vcs.WorktreeState{Dirty: true}

	err := runUpdate(testOrchard(driver), []string{"clean", "dirty"}, "", true)
	if err == nil || !strings.Contains(err.Error(), "dirty (local changes)") {
		t.Fatalf("runUpdate() error = %v, want it to name the worktree holding work", err)
	}
	// The batch is refused whole, so the clean worktree is left alone too.
	if len(driver.removed) != 0 {
		t.Errorf("runUpdate() removed %d worktree(s), want none", len(driver.removed))
	}
}

func TestRunUpdateCheckNeedsAnInspector(t *testing.T) {
	driver := &plainDriver{}
	if err := runAdd(testOrchard(driver), []string{"wt1"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	err := runUpdate(testOrchard(driver), []string{"wt1"}, "", true)
	if err == nil || !strings.Contains(err.Error(), "--check") {
		t.Fatalf("runUpdate() error = %v, want --check refused", err)
	}
	if len(driver.removed) != 0 {
		t.Errorf("runUpdate() removed a worktree it could not check")
	}
}

func TestRunUpdateCheckIsRefusedWithNothingPlanted(t *testing.T) {
	// Otherwise --check would appear to work on a driver that cannot honour it,
	// purely because there happened to be nothing to check yet.
	driver := &plainDriver{}
	err := runUpdate(testOrchard(driver), []string{"wt1"}, "", true)
	if err == nil || !strings.Contains(err.Error(), "--check") {
		t.Fatalf("runUpdate() error = %v, want --check refused", err)
	}
	if len(driver.added) != 0 {
		t.Errorf("runUpdate() planted a worktree it could not check")
	}
}

func TestConfirmRemovalWordingFollowsTheDriver(t *testing.T) {
	// The confirmation must not promise to delete branches a system does not
	// have.
	if got := removalSubject(true); got != "worktree(s) and their branches" {
		t.Errorf("removalSubject(true) = %q", got)
	}
	if got := removalSubject(false); got != "worktree(s)" {
		t.Errorf("removalSubject(false) = %q", got)
	}
}

func TestResolveDriver(t *testing.T) {
	t.Run("an unknown name is reported", func(t *testing.T) {
		_, err := resolveDriver(&Config{RootTree: "/repo", PlantDir: "/plants", VCS: "nosuchvcs"})
		if err == nil || !strings.Contains(err.Error(), "nosuchvcs") {
			t.Errorf("resolveDriver() error = %v, want it to name the missing driver", err)
		}
	})

	t.Run("a configured name is used without detection", func(t *testing.T) {
		// git is registered by this package's tests; naming it must not
		// require the root tree to exist.
		driver, err := resolveDriver(&Config{RootTree: "/nonexistent", PlantDir: "/plants", VCS: "git"})
		if err != nil {
			t.Fatalf("resolveDriver() error = %v", err)
		}
		if driver.Name() != "git" {
			t.Errorf("resolveDriver() = %q, want %q", driver.Name(), "git")
		}
	})
}

// inspectingDriver knows whether its worktrees still hold work, the way a
// driver backing `orchard remove --check` must.
type inspectingDriver struct {
	branchingDriver
	state map[string]vcs.WorktreeState
}

func newInspectingDriver() *inspectingDriver {
	return &inspectingDriver{
		branchingDriver: *newBranchingDriver(),
		state:           map[string]vcs.WorktreeState{},
	}
}

func (*inspectingDriver) Name() string { return "inspecting" }

func (d *inspectingDriver) Inspect(_ string, wt vcs.Worktree) (vcs.WorktreeState, error) {
	return d.state[filepath.Base(wt.Path)], nil
}

func TestRemoveCheckNeedsAnInspector(t *testing.T) {
	// Silently removing without checking would be the dangerous reading of a
	// flag whose whole purpose is caution.
	driver := &plainDriver{}
	if err := runAdd(testOrchard(driver), []string{"wt1"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}

	err := runRemove(testOrchard(driver), []string{"wt1"}, true)
	if err == nil || !strings.Contains(err.Error(), "--check") {
		t.Fatalf("runRemove() error = %v, want --check refused", err)
	}
	if len(driver.removed) != 0 {
		t.Errorf("runRemove() removed a worktree it could not check")
	}
}

func TestRemoveCheckRefusesWorktreesHoldingWork(t *testing.T) {
	driver := newInspectingDriver()
	if err := runAdd(testOrchard(driver), []string{"clean", "dirty", "unpushed"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}
	driver.state["dirty"] = vcs.WorktreeState{Dirty: true}
	driver.state["unpushed"] = vcs.WorktreeState{Unpublished: true}

	err := runRemove(testOrchard(driver), []string{"clean", "dirty", "unpushed"}, true)
	if err == nil {
		t.Fatal("runRemove() error = nil, want a refusal")
	}
	// Every offender is named, so a batch is fixed in one pass.
	for _, want := range []string{"dirty (local changes)", "unpushed (unpushed commits)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("runRemove() error = %q, want it to mention %q", err.Error(), want)
		}
	}
	// Nothing is removed, not even the worktree that was safe: a batch is
	// refused whole rather than part-way through.
	if len(driver.removed) != 0 {
		t.Errorf("runRemove() removed %d worktree(s), want none", len(driver.removed))
	}
}

func TestRemoveCheckAllowsCleanWorktrees(t *testing.T) {
	driver := newInspectingDriver()
	if err := runAdd(testOrchard(driver), []string{"clean"}, ""); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}
	if err := runRemove(testOrchard(driver), []string{"clean"}, true); err != nil {
		t.Fatalf("runRemove() error = %v", err)
	}
	if len(driver.removed) != 1 {
		t.Errorf("runRemove() removed %d worktree(s), want 1", len(driver.removed))
	}
}

func TestRunRemovePreRemove(t *testing.T) {
	t.Run("runs in the worktree directory and allows removal on zero exit", func(t *testing.T) {
		plantDir := t.TempDir()
		wtPath := filepath.Join(plantDir, "wt1")
		if err := os.MkdirAll(wtPath, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}

		driver := newBranchingDriver()
		o := &orchard{
			Config: &Config{
				RootTree:  "/repo",
				PlantDir:  plantDir,
				VCS:       driver.Name(),
				PreRemove: "touch ran-here",
			},
			driver: driver,
			caps:   vcs.CapabilitiesOf(driver),
		}
		if err := runAdd(o, []string{"wt1"}, ""); err != nil {
			t.Fatalf("runAdd() error = %v", err)
		}

		if err := runRemove(o, []string{"wt1"}, false); err != nil {
			t.Fatalf("runRemove() error = %v", err)
		}
		if _, err := os.Stat(filepath.Join(wtPath, "ran-here")); err != nil {
			t.Errorf("expected pre_remove to run inside %s: %v", wtPath, err)
		}
		if len(driver.removed) != 1 {
			t.Errorf("runRemove() removed %d worktree(s), want 1", len(driver.removed))
		}
		if len(driver.deleted) != 1 {
			t.Errorf("runRemove() deleted %d branch(es), want 1", len(driver.deleted))
		}
	})

	t.Run("a non-zero exit prevents the worktree and branch from being removed", func(t *testing.T) {
		plantDir := t.TempDir()
		wtPath := filepath.Join(plantDir, "wt1")
		if err := os.MkdirAll(wtPath, 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}

		driver := newBranchingDriver()
		o := &orchard{
			Config: &Config{
				RootTree:  "/repo",
				PlantDir:  plantDir,
				VCS:       driver.Name(),
				PreRemove: "exit 1",
			},
			driver: driver,
			caps:   vcs.CapabilitiesOf(driver),
		}
		if err := runAdd(o, []string{"wt1"}, ""); err != nil {
			t.Fatalf("runAdd() error = %v", err)
		}

		err := runRemove(o, []string{"wt1"}, false)
		if err == nil || !strings.Contains(err.Error(), "pre_remove failed for worktree \"wt1\"") {
			t.Fatalf("runRemove() error = %v, want pre_remove failure for wt1", err)
		}
		if len(driver.removed) != 0 {
			t.Errorf("runRemove() removed %d worktree(s), want none", len(driver.removed))
		}
		if len(driver.deleted) != 0 {
			t.Errorf("runRemove() deleted %d branch(es), want none", len(driver.deleted))
		}
	})

	t.Run("runs per worktree rather than as a batch precondition", func(t *testing.T) {
		plantDir := t.TempDir()
		for _, name := range []string{"wt1", "wt2"} {
			if err := os.MkdirAll(filepath.Join(plantDir, name), 0o755); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
		}
		if err := os.WriteFile(filepath.Join(plantDir, "wt2", "block"), []byte("x"), 0o644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		driver := newBranchingDriver()
		o := &orchard{
			Config: &Config{
				RootTree:  "/repo",
				PlantDir:  plantDir,
				VCS:       driver.Name(),
				PreRemove: "test ! -f block",
			},
			driver: driver,
			caps:   vcs.CapabilitiesOf(driver),
		}
		if err := runAdd(o, []string{"wt1", "wt2"}, ""); err != nil {
			t.Fatalf("runAdd() error = %v", err)
		}

		err := runRemove(o, []string{"wt1", "wt2"}, false)
		if err == nil || !strings.Contains(err.Error(), "pre_remove failed for worktree \"wt2\"") {
			t.Fatalf("runRemove() error = %v, want pre_remove failure for wt2", err)
		}
		// wt1 passed its pre_remove check and was removed; wt2 was stopped.
		if len(driver.removed) != 1 || driver.removed[0].Name != "wt1" {
			t.Errorf("runRemove() removed %+v, want only wt1", driver.removed)
		}
	})
}
