// Package skills is what ateam tells an agent through skill files: short
// texts an agent reads when a task calls for them. ateam installs one
// into the folder a launch works in when the launch has something to say
// (a VM of its own, for one). The texts are ateam's, in defaults/skills.
//
// A skill is installed where each agent ateam runs looks for one: Claude
// Code in .claude/skills/NAME/SKILL.md, Codex in
// .agents/skills/NAME/SKILL.md. The file is the same for both: a header
// with a name and a description, then the text. It is installed for both
// whatever the launch's agent is: a launch may run no agent at all, and
// a folder is worked in by more than one.
package skills

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/ateam/defaults"
)

// The skills ateam can install, by the name of their file in
// defaults/skills.
const (
	// VM tells an agent it has a Linux VM, and the commands that reach it.
	VM = "vm"
)

// prefix starts the folder of every skill ateam installs: what is ateam's
// in a project's skills is told from what is the project's.
const prefix = "ateam-"

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Text is the skill's file, as ateam installs it.
func Text(name string) ([]byte, error) {
	if !nameRE.MatchString(name) {
		return nil, fmt.Errorf("skill %q: not a skill's name", name)
	}
	data, err := defaults.FS.ReadFile("skills/" + name + ".md")
	if err != nil {
		return nil, fmt.Errorf("skill %q: %w", name, err)
	}
	return data, nil
}

// agentDirs are the folders, in the folder a launch works in, where an
// agent looks for skills: Claude Code's, then Codex's.
var agentDirs = []string{filepath.Join(".claude", "skills"), filepath.Join(".agents", "skills")}

// Dirs are the folders the skill is installed in, in the folder a launch
// works in: one an agent.
func Dirs(workDir, name string) []string {
	dirs := make([]string, len(agentDirs))
	for i, d := range agentDirs {
		dirs[i] = filepath.Join(workDir, d, prefix+name)
	}
	return dirs
}

// Install writes the skill into the folder a launch works in, for each
// agent, in place of the one there: the file is ateam's, written again at each launch that
// has it, and not meant to be edited. Its folder ignores itself for git,
// so the project's own .gitignore is not touched. The file is left there
// after the launch: other launches of the folder may be using it, and
// its text says how an agent checks that it applies. more is added at
// its end: what is this launch's own (the ports of its VM), "" for none.
func Install(workDir, name, more string) error {
	text, err := Text(name)
	if err != nil {
		return err
	}
	text = append(text, more...)
	// Each agent's is tried: one that cannot be written (a folder the
	// project protects) does not keep the other from being told.
	var errs []error
	for _, dir := range Dirs(workDir, name) {
		errs = append(errs, installIn(dir, text))
	}
	return errors.Join(errs...)
}

func installIn(dir string, text []byte) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("# Written by ateam: this folder is not the project's.\n*\n"), 0o644); err != nil {
		return err
	}
	return writeWhole(filepath.Join(dir, "SKILL.md"), text)
}

// writeWhole puts data at path in one step: an agent that reads the file
// while a launch writes it again never sees half of it.
func writeWhole(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".skill-*")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
	}
	return err
}
