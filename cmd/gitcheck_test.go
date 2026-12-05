package cmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ateam/internal/container"
)

func gitCheckRepo(t *testing.T) string {
	t.Helper()
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, ".git", "config"), []byte("[core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return work
}

// The unattended git check starts when a sandboxed run is prepared, once
// per working folder however many runs there are, and reports at the end
// what changed in between.
func TestGitChecksAroundUnattendedRuns(t *testing.T) {
	work, state := gitCheckRepo(t), t.TempDir()
	checks := &gitChecks{}
	sc := &container.SandboxContainer{
		Kind: "ateam-fence", WorkDir: work,
		OnPrepare: func(context.Context) error { return checks.start(work, state) },
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := sc.Clone().Prepare(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(checks.checks) != 1 {
		t.Fatalf("%d checks for one working folder", len(checks.checks))
	}

	hook := filepath.Join(work, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if !checks.finish(&out) {
		t.Fatal("a planted hook must be reported")
	}
	if !strings.Contains(out.String(), "pre-commit (added)") || !strings.Contains(out.String(), state) {
		t.Errorf("report = %q", out.String())
	}
	if checks.finish(&out) {
		t.Error("a second finish has nothing left to report")
	}
}

func TestGitCheckWithoutChangeOrRepository(t *testing.T) {
	work, state := gitCheckRepo(t), t.TempDir()
	checks := &gitChecks{}
	if err := checks.start(work, state); err != nil {
		t.Fatal(err)
	}
	// A folder that is no repository is not checked, and is not an error.
	if err := checks.start(t.TempDir(), state); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if checks.finish(&out) || out.Len() != 0 {
		t.Errorf("nothing changed, got %q", out.String())
	}
	if left, _ := os.ReadDir(state); len(left) != 0 {
		t.Errorf("the copies of an unchanged repository must be removed, left %d", len(left))
	}
	// Nothing prepared (a dry run): nothing to report.
	if (&gitChecks{}).finish(&out) {
		t.Error("no check was started")
	}
}
