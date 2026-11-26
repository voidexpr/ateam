package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/ateam/internal/sandboxpolicy"
)

// gitCheck compares the files of a working folder's repository that git
// runs or reads outside a sandbox later (.git/config, .git/hooks) around
// a sandboxed command. The policy keeps them read-only; they are compared
// afterwards all the same, in case a backend could not, and a change is
// reported with the copy to restore from.
type gitCheck struct {
	guard     sandboxpolicy.GitGuard
	backupDir string
}

// startGitCheck records the guarded files of workDir and copies them to
// backupDir. It returns nil without a repository in workDir.
func startGitCheck(workDir, backupDir string) (*gitCheck, error) {
	guard, guarded := sandboxpolicy.SnapshotGit(workDir)
	if !guarded {
		return nil, nil
	}
	if err := guard.Backup(backupDir); err != nil {
		return nil, fmt.Errorf("cannot back up .git/config and .git/hooks: %w", err)
	}
	return &gitCheck{guard: guard, backupDir: backupDir}, nil
}

// finish reports whether the guarded files changed since the check
// started. A change is listed on w and the copies are kept; without one
// the copies are removed. Safe on a nil check.
func (c *gitCheck) finish(w io.Writer) bool {
	if c == nil {
		return false
	}
	changed := c.guard.Changed()
	if len(changed) == 0 {
		_ = os.RemoveAll(c.backupDir)
		return false
	}
	fmt.Fprintf(w, "\nateam: the command changed files git runs or reads outside the sandbox:\n")
	for _, name := range changed {
		fmt.Fprintf(w, "  %s\n", name)
	}
	fmt.Fprintf(w, "Review them before using git here. The versions from before the run are in:\n  %s\n", c.backupDir)
	return true
}

// gitCheckExitCode is the exit code of a command that ran to its end but
// changed the guarded files.
const gitCheckExitCode = 3

// gitChecks holds the git checks of the unattended runs of one ateam
// command: one per working folder, started when the first sandboxed run
// there is prepared, finished once when the command ends. The runs of a
// command share their working folder and may overlap, so a change cannot
// be attributed to one of them.
//
// Runs are prepared from pool workers: every access takes the mutex.
type gitChecks struct {
	mu     sync.Mutex
	checks map[string]*gitCheck // by working folder; nil without a repository
}

// runGitChecks is the registry of this process. The pointer never changes.
var runGitChecks = &gitChecks{}

// start begins the check of workDir unless one is running already.
func (g *gitChecks) start(workDir, stateDir string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.checks[workDir]; ok {
		return nil
	}
	check, err := startGitCheck(workDir, filepath.Join(stateDir, fmt.Sprintf("git.%d.%d", os.Getpid(), len(g.checks)+1)))
	if err != nil {
		return err
	}
	if g.checks == nil {
		g.checks = map[string]*gitCheck{}
	}
	g.checks[workDir] = check
	return nil
}

// finish ends every check and reports whether one found a change.
func (g *gitChecks) finish(w io.Writer) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	dirs := make([]string, 0, len(g.checks))
	for dir := range g.checks {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	changed := false
	for _, dir := range dirs {
		if g.checks[dir].finish(w) {
			changed = true
		}
	}
	g.checks = nil
	return changed
}
